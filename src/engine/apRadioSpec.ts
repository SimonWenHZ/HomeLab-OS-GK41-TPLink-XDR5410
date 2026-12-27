// Vendor ratings, not measurements.
//
// This home runs two TL-XDR5410 易展版 units (the GK41 gateway's own radio plus
// the mesh node in the master bedroom). That model is AX5400, not AX3000: the
// vendor rates it at 5G 4804 Mbps (4×4, 160 MHz) + 2.4G 574 Mbps. TP-Link spec:
// https://service.tp-link.com.cn/download/pdf/2568.pdf
//
// The firmware's own "max rate" field moves around with channel width and the
// negotiated rate of whatever client is associated, so it reads low and drifts.
// The cards show what the hardware is rated for instead, and say so.
export const AP_SPEC = {
  family: "AX5400",
  peak24Mbps: 574,
  peak5gMbps: 4804,
} as const;
