// Native H.264 screen capture bridge for Lumferry HarmonyOS NEXT client.
// Frames delivered to ArkTS already use the wire format:
//   byte0 flags (1=config, 2=key, 0=delta) + bytes1..4 PTS ms big-endian + Annex-B H.264.
export const startCapture: (width: number, height: number, callback: (frame: ArrayBuffer) => void) => void;
export const stopCapture: () => void;
export const requestKeyFrame: () => void;