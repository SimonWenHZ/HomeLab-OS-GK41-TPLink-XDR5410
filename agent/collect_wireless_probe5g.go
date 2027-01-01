package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab-agent/internal/sysx"
)

// The router's own wireless card is not part of the served LAN (br-lan carries
// no radio), so it can be borrowed as a sensor. It sits in a closed box, which
// makes it useless for neighbour statistics but good enough to answer one
// question the AP firmware refuses to answer: which 5 GHz channel our own BSS is
// actually beaconing on.

const (
	probe5GIface      = "wlan0"
	probe5GScanBudget = 30 * time.Second
	// probe5GCacheTTL is how long one sweep is reused. Waking the card costs
	// several seconds, and a working channel only changes when the AP reboots.
	probe5GCacheTTL = 10 * time.Minute
	probe5GSource   = "probe-5g"
	probe5GLabel    = "GK41 探针"
)

// probe5GFreqs are the non-DFS 5 GHz centre frequencies usable in CN. DFS
// channels are skipped so a sweep never waits out a radar check.
var probe5GFreqs = []string{"5180", "5200", "5220", "5240", "5745", "5765", "5785", "5805", "5825"}

// probe5GBSS is one parsed beacon block from the sweep.
type probe5GBSS struct {
	BSSID string
	SSID  string
	Freq  int
	Sig   int
	Chan  int
	Width int
}

// probe5GResult is the answer a sweep can give: the channel and width of one of
// our own SSIDs plus the signal the card heard it at.
type probe5GResult struct {
	SSID      string
	BSSID     string
	Channel   int
	WidthMHz  int
	SignalDbm int
	At        time.Time
}

var (
	probe5GMu     sync.Mutex
	probe5GCached *probe5GResult
)

var (
	reProbeSSID  = regexp.MustCompile(`SSID:\s*(.*)$`)
	reProbeFreq  = regexp.MustCompile(`freq:\s*([0-9]+\.[0-9]+)`)
	reProbeSig   = regexp.MustCompile(`signal:\s*(-[0-9.]+)\s*dBm`)
	reProbeWidth = regexp.MustCompile(`channel width:\s*[0-9]+\s*\((\d+)\s*MHz\)`)
	reProbeChan  = regexp.MustCompile(`primary channel:\s*(\d+)`)
)

// probeTool resolves one helper binary, tolerating the minimal PATH a service
// environment provides.
func probeTool(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// parseProbe5GScan splits "iw scan" output into beacon blocks. A block without
// a frequency is dropped: it cannot be placed on the band.
func parseProbe5GScan(raw string) []probe5GBSS {
	var out []probe5GBSS
	var cur *probe5GBSS
	flush := func() {
		if cur != nil && cur.BSSID != "" && cur.Freq >= 5000 {
			if cur.Chan == 0 {
				cur.Chan = (cur.Freq - 5000) / 5
			}
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "BSS ") {
			flush()
			bssid := strings.TrimSpace(strings.TrimPrefix(trim, "BSS "))
			if i := strings.Index(bssid, "("); i > 0 {
				bssid = strings.TrimSpace(bssid[:i])
			}
			cur = &probe5GBSS{BSSID: bssid}
			continue
		}
		if cur == nil {
			continue
		}
		if m := reProbeFreq.FindStringSubmatch(trim); len(m) == 2 {
			if f, err := strconv.ParseFloat(m[1], 64); err == nil {
				cur.Freq = int(f)
			}
		}
		if m := reProbeSig.FindStringSubmatch(trim); len(m) == 2 {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				cur.Sig = int(v)
			}
		}
		if m := reProbeSSID.FindStringSubmatch(trim); len(m) == 2 && cur.SSID == "" {
			cur.SSID = strings.TrimSpace(m[1])
		}
		if m := reProbeWidth.FindStringSubmatch(trim); len(m) == 2 {
			if w, err := strconv.Atoi(m[1]); err == nil {
				cur.Width = w
			}
		}
		if m := reProbeChan.FindStringSubmatch(trim); len(m) == 2 {
			if c, err := strconv.Atoi(m[1]); err == nil {
				cur.Chan = c
			}
		}
	}
	flush()
	return out
}

// find5GPHY returns the phy index that advertises a 5 GHz band.
func find5GPHY(ctx context.Context, iw string) string {
	paths, err := filepath.Glob("/sys/class/ieee80211/phy*")
	if err != nil {
		return ""
	}
	sort.Strings(paths)
	for _, p := range paths {
		name := filepath.Base(p)
		out, err := sysx.Command(ctx, iw, "phy", name, "info").Output()
		if err != nil {
			continue
		}
		if strings.Contains(string(out), "Band 2:") {
			return name
		}
	}
	return ""
}

// pickOwn5G chooses the beacon that belongs to this site: an SSID that starts
// with the 2.4 GHz SSID, strongest first.
func pickOwn5G(bsses []probe5GBSS, baseSSID string) (probe5GBSS, bool) {
	base := strings.ToLower(strings.TrimSpace(baseSSID))
	var best probe5GBSS
	found := false
	for _, b := range bsses {
		if b.SSID == "" || b.Chan < 36 {
			continue
		}
		if base != "" && !strings.HasPrefix(strings.ToLower(b.SSID), base) {
			continue
		}
		if !found || b.Sig > best.Sig {
			best = b
			found = true
		}
	}
	return best, found
}

// sweep5G creates the throwaway interface, scans, and always removes it again.
func sweep5G(parent context.Context, iw, phy string) []probe5GBSS {
	ctx, cancel := context.WithTimeout(parent, probe5GScanBudget)
	defer cancel()
	_, _ = sysx.Command(ctx, iw, "dev", probe5GIface, "del").Output()
	if _, err := sysx.Command(ctx, iw, "phy", phy, "interface", "add", probe5GIface, "type", "managed").Output(); err != nil {
		return nil
	}
	defer cleanupProbe5G(iw)
	if ip := probeTool("ip", "/sbin/ip", "/usr/sbin/ip"); ip != "" {
		if _, err := sysx.Command(ctx, ip, "link", "set", probe5GIface, "up").Output(); err != nil {
			return nil
		}
	}
	args := append([]string{"dev", probe5GIface, "scan", "freq"}, probe5GFreqs...)
	raw, _ := sysx.Command(ctx, iw, args...).CombinedOutput()
	return parseProbe5GScan(string(raw))
}

// cleanupProbe5G runs on its own deadline: the scan context may already be
// expired by the time the deferred removal happens.
func cleanupProbe5G(iw string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = sysx.Command(ctx, iw, "dev", probe5GIface, "del").Output()
}

// probe5GWorkingChannel sweeps (or replays a cached sweep) and reports our own
// 5 GHz operating channel.
func probe5GWorkingChannel(parent context.Context, baseSSID string) (probe5GResult, bool) {
	probe5GMu.Lock()
	if c := probe5GCached; c != nil && time.Since(c.At) < probe5GCacheTTL {
		res := *c
		probe5GMu.Unlock()
		return res, true
	}
	probe5GMu.Unlock()

	iw := probeTool("iw", "/usr/sbin/iw", "/sbin/iw")
	if iw == "" {
		return probe5GResult{}, false
	}
	ctx, cancel := context.WithTimeout(parent, probe5GScanBudget)
	defer cancel()
	if mp := probeTool("modprobe", "/sbin/modprobe", "/usr/sbin/modprobe"); mp != "" {
		_, _ = sysx.Command(ctx, mp, "ath10k_pci").Output()
	}
	phy := find5GPHY(ctx, iw)
	if phy == "" {
		return probe5GResult{}, false
	}
	own, ok := pickOwn5G(sweep5G(ctx, iw, phy), baseSSID)
	if !ok {
		return probe5GResult{}, false
	}
	res := probe5GResult{
		SSID:      own.SSID,
		BSSID:     own.BSSID,
		Channel:   own.Chan,
		WidthMHz:  own.Width,
		SignalDbm: own.Sig,
		At:        time.Now(),
	}
	probe5GMu.Lock()
	probe5GCached = &res
	probe5GMu.Unlock()
	return res, true
}

// probeRadio5G turns a sweep into the 5 GHz row of the radio table. It carries
// no neighbour evidence: a card inside a closed box hears almost nothing, so
// claiming an empty band from its position would be a fabricated measurement.
func probeRadio5G(parent context.Context, baseSSID string, clients5g int) (RadioTelemetry, bool) {
	res, ok := probe5GWorkingChannel(parent, baseSSID)
	if !ok || res.Channel <= 0 {
		return RadioTelemetry{}, false
	}
	radio := RadioTelemetry{
		Iface:        probe5GLabel,
		SSID:         res.SSID,
		Band:         "5 GHz",
		Channel:      res.Channel,
		WidthMHz:     res.WidthMHz,
		ClientsCount: clients5g,
		Source:       probe5GSource,
	}
	if mhz := wifiChannelToFreqMHz(res.Channel); mhz > 0 {
		radio.FreqGHz = strconv.FormatFloat(float64(mhz)/1000, 'f', 3, 64)
	}
	return radio, true
}
