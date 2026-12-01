"""Renders Agent Ping's notification sound (assets/sounds/agentping.wav) as 16-bit mono WAV (iOS and Android both play it as is).

Each note is a small bell: a sine with a few inharmonic partials, a 4 ms attack and an exponential decay.
Usage: python3 make.py ..   (from assets/sounds/src)
"""
import math, struct, sys, wave

RATE = 44100

def bell(freq, start, length, gain=1.0, decay=6.0):  # start in samples, length in seconds
    partials = [(1.0, 1.0), (2.0, 0.35), (3.01, 0.12), (4.17, 0.06)]
    out = []
    for i in range(int(length * RATE)):
        t = i / RATE
        env = min(1.0, t / 0.004) * math.exp(-decay * t)
        s = sum(a * math.exp(-decay * (m - 1) * 0.6 * t) * math.sin(2 * math.pi * freq * m * t) for m, a in partials)
        out.append((start + i, gain * env * s))
    return out

def render(notes, total):
    buf = [0.0] * int(total * RATE)
    for n in notes:
        for i, v in bell(*n):
            if i < len(buf):
                buf[i] += v
    peak = max(abs(v) for v in buf) or 1.0
    fade = int(0.03 * RATE)
    for i in range(fade):
        buf[-1 - i] *= i / fade
    return [v / peak * 0.85 for v in buf]

def note(name):
    names = {'C': -9, 'D': -7, 'E': -5, 'F': -4, 'G': -2, 'A': 0, 'B': 2}
    return 440.0 * 2 ** ((names[name[0]] + 12 * (int(name[1]) - 4)) / 12)

# Two rising bell notes a fifth apart (E6, B6), 110 ms apart: picked from three candidates on 2026-11-11.
SOUNDS = {
    'agentping': ([(note('E6'), 0, 0.9), (note('B6'), int(0.11 * RATE), 0.9)], 1.0),
}

out_dir = sys.argv[1]
for name, (notes, total) in SOUNDS.items():
    samples = render(notes, total)
    with wave.open(f'{out_dir}/{name}.wav', 'wb') as w:
        w.setnchannels(1); w.setsampwidth(2); w.setframerate(RATE)
        w.writeframes(b''.join(struct.pack('<h', int(v * 32767)) for v in samples))
    print(name)
