#!/usr/bin/env python3
"""Generate README-ready speedup charts from two Go benchmark files (stdlib only)."""

import math
import re
from collections import defaultdict
from html import escape
from pathlib import Path
from statistics import median, geometric_mean


def read(path):
    rows = defaultdict(list)
    meta = {}
    for line in Path(path).read_text(encoding="utf-8-sig").splitlines():
        key, sep, value = line.partition(":")
        if sep and key in ("cpu", "goarch"):
            meta[key] = value.strip()
        fields = line.split()
        if len(fields) >= 4 and fields[0].startswith("Benchmark") and fields[1].isdigit():
            metrics = dict(zip(fields[3::2], fields[2::2]))
            if "ns/op" in metrics:
                rows[fields[0]].append(float(metrics["ns/op"]))
    if not rows or any(not math.isfinite(v) or v <= 0 for r in rows.values() for v in r):
        raise ValueError(f"No valid positive benchmark times in {path}")
    return {n: median(r) for n, r in rows.items()}, meta


def render(base, current, note):
    if base.keys() != current.keys():
        raise ValueError("Benchmark sets differ")
    groups = {k: [] for k in ("Decode", "Encode")}
    for n, t in base.items():
        name = re.sub(r"-\d+$", "", n).removeprefix("Benchmark")
        k = next((k for k in groups if name.startswith(k)), None)
        if k is None:
            raise ValueError(f"Unexpected benchmark {n}")
        groups[k].append((name[len(k) :], t / current[n]))
    if any(not r for r in groups.values()):
        raise ValueError("Both Encode and Decode benchmarks are required")
    for rows in groups.values():
        rows.sort(key=lambda r: -r[1])
    W = 1040
    H = 252 + 35 * max(map(len, groups.values()))
    ink, muted, blue, red = "#7a7a7a", "#707b84", "#5b7e90", "#a2686d"
    s = [
        f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}" viewBox="0 0 {W} {H}" role="img" aria-labelledby="title desc">',
        '<title id="title">PNG speedup over Go image/png</title>',
        '<desc id="desc">Median standard library runtime divided by optimized runtime. Higher values are faster.</desc>',
        '<g font-family="Arial, Helvetica, sans-serif">',
    ]

    def text(x, y, v, size=15, color=ink, bold=False, anchor="start"):
        s.append(
            f'<text x="{x}" y="{y}" font-size="{size}" fill="{color}" font-weight="{700 if bold else 400}" text-anchor="{anchor}">{escape(str(v))}</text>'
        )

    def line(x1, y1, x2, y2, c, sw=1, dash=""):
        s.append(
            f'<line x1="{x1:.2f}" y1="{y1:.2f}" x2="{x2:.2f}" y2="{y2:.2f}" stroke="{c}" stroke-width="{sw}" {f"stroke-dasharray={chr(34)}{dash}{chr(34)}" if dash else ""}/>'
        )

    def rect(x, y, w, h, c, r=0):
        s.append(f'<rect x="{x:.2f}" y="{y:.2f}" width="{w:.2f}" height="{h:.2f}" rx="{r}" fill="{c}"/>')

    all_ratios = [r for rows in groups.values() for _, r in rows]
    text(28, 39, "PNG performance vs Go image/png", 26, bold=True)
    text(28, 65, "Speedup from median runtime  ·  higher is better", 15, muted)
    text(W - 28, 42, f"{geometric_mean(all_ratios):.2f}×", 34, blue, True, "end")
    text(W - 28, 66, "overall geomean", 13, muted, False, "end")
    line(28, 85, W - 28, 85, "#a0a7ae")
    aliases = {
        "GrayWithBufferPool": "Gray (pool)",
        "NRGBOpaque": "NRGBA opaque",
        "RGBOpaque": "RGBA opaque",
        "NRGBAOpaque": "NRGBA opaque",
        "NRGBAGradient": "NRGBA gradient",
        "Interlacing": "Interlaced",
    }
    y0 = 188
    bottom = y0 + 35 * max(map(len, groups.values())) - 14
    for i, (kind, rows) in enumerate(groups.items()):
        left = 28 + i * 506
        a, b = left + 137, left + 421
        text(left, 119, kind, 22, bold=True)
        text(left + 470, 119, f"{geometric_mean(r for _,r in rows):.2f}× geomean", 15, blue, True, "end")
        ratios = [r for _, r in rows]
        hi = max(2, math.ceil(max(ratios)))
        ticks = list(range(hi + 1)) if hi <= 8 else [0, 1, hi / 2, hi]
        pos = lambda v: a + (b - a) * v / hi
        for t in ticks:
            x = pos(t)
            line(x, 162, x, bottom, "#a0a7ae" if t != 1 else "#7a848d", 1 if t != 1 else 1.6, "4 4" if t == 1 else "")
            text(x, 151, f"{t:g}×", 11, muted, t == 1, "middle")
        for j, (n, r) in enumerate(rows):
            y = y0 + j * 35
            color = blue if r >= 1 else red
            text(left, y + 5, aliases.get(n, n), 14, ink)
            rect(a, y - 9, pos(r) - a, 18, color, 3)
            text(left + 470, y + 5, f"{r:.2f}×", 15, color, True, "end")
        line(pos(1), 162, pos(1), bottom, "#7a848d", 1.6, "4 4")
    line(520, 101, 520, bottom, "#a0a7ae")
    line(28, H - 65, W - 28, H - 65, "#a0a7ae")
    text(28, H - 44, "Dashed line: stdlib parity (1×). Each panel has its own linear scale.", 13, muted)
    text(W - 28, H - 44, "Median ratios; see benchstat for significance.", 12, muted, False, "end")
    text(28, H - 21, note, 12, muted)
    return "\n".join(s + ["</g></svg>"]) + "\n"


if __name__ == "__main__":
    base, base_meta = read("bench_baseline_stdlib.txt")
    current, current_meta = read("bench_baseline.txt")
    if base_meta != current_meta:
        raise ValueError("Benchmark CPU or architecture differs")
    cpu = re.sub(r" \d+-Core Processor$", "", current_meta.get("cpu", ""))
    note = " · ".join(v for v in (cpu, current_meta.get("goarch", "")) if v)
    output = Path("benchmarks.svg")
    output.write_text(render(base, current, note), encoding="utf-8")
    print(f"Generated {output}")
