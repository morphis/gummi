// pcm-worklet.js — AudioWorkletProcessor that downsamples microphone audio
// to 16 kHz mono signed 16-bit PCM (little-endian) and posts ~100 ms chunks
// (1600 samples = 3200 bytes) to the main thread for streaming to Puder.

const TARGET_RATE = 16000
const CHUNK_SAMPLES = 1600

class PcmCaptureProcessor extends AudioWorkletProcessor {
  constructor () {
    super()
    this._ratio = sampleRate / TARGET_RATE
    this._pos = 0
    this._out = new Int16Array(CHUNK_SAMPLES)
    this._fill = 0
  }

  process (inputs) {
    const ch = inputs[0]?.[0]
    if (!ch || ch.length === 0) return true

    const ratio = this._ratio
    let pos = this._pos
    const len = ch.length

    while (pos < len) {
      const idx = Math.floor(pos)
      const frac = pos - idx
      const s0 = ch[idx]
      const s1 = idx + 1 < len ? ch[idx + 1] : s0
      const sample = s0 + (s1 - s0) * frac
      const clamped = sample < -1 ? -1 : (sample > 1 ? 1 : sample)
      this._out[this._fill++] = clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767)

      if (this._fill >= CHUNK_SAMPLES) {
        const buf = this._out.buffer
        this.port.postMessage(buf, [buf])
        this._out = new Int16Array(CHUNK_SAMPLES)
        this._fill = 0
      }
      pos += ratio
    }
    this._pos = pos - len
    return true
  }
}

registerProcessor('pcm-capture', PcmCaptureProcessor)
