#!/usr/bin/env python3
"""Render benchmarks.svg from two Go benchmark logs in the working directory."""

import math
import re
from collections import defaultdict
from html import escape
from pathlib import Path
from statistics import geometric_mean, median

BASE = "bench_baseline_stdlib.txt"
CURRENT = "bench_baseline.txt"
OUTPUT = "benchmarks.svg"

INK = "#7a7a7a"
MUTED = "#707b84"
BLUE = "#5b7e90"
GREEN = "#45836c"
RED = "#a2686d"
GRID = "#a0a7ae"

ALIASES = {
    "GrayWithBufferPool": "Gray (pool)",
    "NRGBOpaque": "NRGBA opaque",
    "RGBOpaque": "RGBA opaque",
    "NRGBAOpaque": "NRGBA opaque",
    "NRGBAGradient": "NRGBA gradient",
    "Interlacing": "Interlaced",
    "RGBA64Alpha": "RGBA64 alpha",
}


def read(path):
    rows = defaultdict(list)
    meta = {}
    for line in Path(path).read_text(encoding="utf-8-sig").splitlines():
        key, sep, value = line.partition(":")
        if sep and key in ("cpu", "goarch", "goos", "pkg"):
            meta[key] = value.strip()
        fields = line.split()
        if len(fields) < 4 or not fields[0].startswith("Benchmark") or not fields[1].isdigit():
            continue
        metrics = dict(zip(fields[3::2], fields[2::2]))
        if "ns/op" not in metrics:
            continue
        required = ["ns/op", "MPix/s", "B/op", "allocs/op"]
        if fields[0].startswith("BenchmarkEncode"):
            required.append("PNG-B/op")
        try:
            sample = {key: float(metrics[key]) for key in required}
        except (KeyError, ValueError) as err:
            raise ValueError(f"Invalid metrics in {path}: {line}") from err
        if any(not math.isfinite(v) or v < 0 for v in sample.values()) or sample["ns/op"] <= 0:
            raise ValueError(f"Invalid metric value in {path}: {line}")
        rows[fields[0]].append(sample)
    if not rows:
        raise ValueError(f"No benchmarks found in {path}")
    medians = {name: {key: median(s[key] for s in samples) for key in samples[0]}
               for name, samples in rows.items()}
    return medians, meta, {len(samples) for samples in rows.values()}


def number(value):
    return f"{value:,.1f}".removesuffix(".0").replace(",", " ")


def delta_text(delta):
    if delta == 0:
        return "0.0%"
    pct = delta * 100
    # Keep a nearly complete reduction distinct from an actual 100% reduction.
    for digits in range(1, 7):
        rounded = round(pct, digits)
        if rounded != 0 and (pct <= -100 or rounded != -100):
            return f"{pct:+.{digits}f}%"
    if pct < 0 and pct > -0.000001:
        return "−<0.000001%"
    if pct > 0 and pct < 0.000001:
        return "+<0.000001%"
    return ">−100%"


def render(base, current, meta, counts):
    if base.keys() != current.keys():
        raise ValueError(f"Benchmark sets differ: {sorted(base.keys() ^ current.keys())}")
    groups = {"Decode": [], "Encode": []}
    for name, b in base.items():
        clean = re.sub(r"-\d+$", "", name).removeprefix("Benchmark")
        kind = next((k for k in groups if clean.startswith(k)), None)
        if kind is None:
            raise ValueError(f"Unexpected benchmark: {name}")
        label = clean[len(kind):]
        c = current[name]
        groups[kind].append((ALIASES.get(label, label), b["ns/op"] / c["ns/op"], b, c))
    if any(not rows for rows in groups.values()):
        raise ValueError("Both Encode and Decode benchmarks are required")
    for rows in groups.values():
        rows.sort(key=lambda r: (-r[1], r[0]))

    # Fixed independent columns reproduce the approved stacked-bars layout.
    width = 1120
    row_h = 79
    first_y = 188
    longest = max(map(len, groups.values()))
    height = 265 + longest * row_h
    ratios = [r[1] for rows in groups.values() for r in rows]
    hi = max(2, math.ceil(max(ratios)))
    ticks = list(range(hi + 1)) if hi <= 8 else sorted({0, 1, hi / 2, hi})
    out = [
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="{height}" viewBox="0 0 {width} {height}" role="img" aria-labelledby="title desc">',
        '<title id="title">PNG performance vs Go image/png</title>',
        '<desc id="desc">Median runtime speedup and resource deltas relative to Go image/png. Thick bars show speedup; thin bars show changes in allocations, allocated bytes and encoded PNG size.</desc>',
        '<g font-family="Arial, Helvetica, sans-serif">',
    ]

    def text(x, y, value, size=14, color=INK, bold=False, anchor="start"):
        out.append(f'<text x="{x:.2f}" y="{y:.2f}" font-size="{size}" fill="{color}" font-weight="{700 if bold else 400}" text-anchor="{anchor}">{escape(str(value))}</text>')

    def line(x1, y1, x2, y2, color=GRID, sw=1, dash=""):
        extra = f' stroke-dasharray="{dash}"' if dash else ""
        out.append(f'<line x1="{x1:.2f}" y1="{y1:.2f}" x2="{x2:.2f}" y2="{y2:.2f}" stroke="{color}" stroke-width="{sw}"{extra}/>')

    def rect(x, y, w, h, color, radius=0, opacity=1):
        out.append(f'<rect x="{x:.2f}" y="{y:.2f}" width="{w:.2f}" height="{h:.2f}" rx="{radius}" fill="{color}" opacity="{opacity}"/>')

    def resource(left, y, label, b, c, show_counts=False):
        x0, mid, x1 = left + 220, left + 281, left + 342
        text(left + 150, y + 4, label, 11, MUTED)
        line(x0, y, x1, y, GRID, .7)
        line(mid, y - 5, mid, y + 5, MUTED)
        if b == 0 and c != 0:
            # Relative change from zero is undefined, not +100%.
            text(left + 352, y + 4, "new", 11, RED, True)
        else:
            delta = c / b - 1 if b else 0
            color = GREEN if delta < 0 else RED if delta > 0 else MUTED
            w = 61 * min(1, abs(delta))
            if w > 0:
                rect(mid - w if delta < 0 else mid, y - 3, w, 6, color, min(1, w / 2))
            text(left + 352, y + 4, delta_text(delta), 11, color, True)
        if show_counts:
            text(left + 516, y + 4, f"{number(b)} → {number(c)}", 10, MUTED, anchor="end")

    text(28, 39, "PNG performance vs Go image/png", 26, bold=True)
    text(28, 65, "Median speedup · resource changes relative to stdlib", 14, MUTED)
    text(width - 28, 42, f"{geometric_mean(ratios):.2f}×", 34, BLUE, True, "end")
    text(width - 28, 65, "overall geomean", 13, MUTED, anchor="end")
    line(28, 85, width - 28, 85)

    for i, (kind, rows) in enumerate(groups.items()):
        left = 28 + 548 * i
        start, end = left + 150, left + 452
        text(left, 119, kind, 22, bold=True)
        text(left + 516, 119, f"{geometric_mean(r[1] for r in rows):.2f}× geomean", 15, BLUE, True, "end")
        for tick in ticks:
            text(start + (end - start) * tick / hi, 151, f"{tick:g}×", 11, MUTED, tick == 1, "middle")
        for j, (label, speed, b, c) in enumerate(rows):
            y = first_y + j * row_h
            text(left, y, label, 14, bold=True)
            text(left, y + 18, f"{b['MPix/s']:.1f} → {c['MPix/s']:.1f}", 11, MUTED)
            text(left, y + 31, "MPix/s", 10, MUTED)
            rect(start, y - 14, end - start, 17, GRID, 3, .12)
            color = BLUE if speed >= 1 else RED
            rect(start, y - 14, (end - start) * speed / hi, 17, color, 3)
            parity = start + (end - start) / hi
            line(parity, y - 16, parity, y + 5, MUTED, 1.25, "3 3")
            text(left + 516, y, f"{speed:.2f}×", 15, color, True, "end")
            resource(left, y + 16, "allocs", b["allocs/op"], c["allocs/op"], True)
            resource(left, y + 30, "memory", b["B/op"], c["B/op"])
            if kind == "Encode":
                resource(left, y + 44, "PNG size", b["PNG-B/op"], c["PNG-B/op"])
            line(left, y + 58, left + 516, y + 58, GRID, .5)

    line(560, 101, 560, first_y + longest * row_h - 8, GRID, .7)
    line(28, height - 58, width - 28, height - 58)
    text(28, height - 38, "Speedup: stdlib / optimized runtime. Thin bars: resource change, −100% … 0 … +100% (left = less; bars clipped).", 12, MUTED)
    cpu = re.sub(r" \d+-Core Processor$", "", meta.get("cpu", ""))
    note = " · ".join(v for v in (cpu, meta.get("goarch", "")) if v)
    count = str(next(iter(counts))) if len(counts) == 1 else f"{min(counts)}–{max(counts)}"
    text(28, height - 18, f"Median of {count} samples per benchmark · {note} · memory = allocated B/op · see benchstat for significance.", 12, MUTED)
    return "\n".join(out + ["</g></svg>", ""])


def main():
    base, bm, bc = read(BASE)
    current, cm, cc = read(CURRENT)
    if bm != cm:
        raise ValueError(f"Benchmark environments differ: {bm} vs {cm}")
    Path(OUTPUT).write_text(render(base, current, cm, bc | cc), encoding="utf-8")
    print(f"Generated {OUTPUT}")


if __name__ == "__main__":
    main()
