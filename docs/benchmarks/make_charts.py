# Draws the README charts (light and dark SVGs) from chart-data.json.
# Needs matplotlib and the Inter font.
#
#   python3 docs/benchmarks/make_charts.py docs/images docs/benchmarks/chart-data.json

import json
import os
import sys

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.lines import Line2D
from matplotlib.patches import PathPatch
from matplotlib.path import Path
from matplotlib.ticker import FuncFormatter, NullLocator

OUT = sys.argv[1]
DATA = json.load(open(sys.argv[2]))
PREVIEW = len(sys.argv) > 3 and sys.argv[3] == "--preview"

os.makedirs(OUT, exist_ok=True)

matplotlib.rcParams.update({
    "font.family": "Inter",
    "svg.fonttype": "path",
    "svg.hashsalt": "overbook",
    "axes.unicode_minus": False,
})

THEMES = {
    "light": {
        "surface": "#ffffff", "ink": "#191919", "ink2": "#666666",
        "grid": "#e7e7e7", "axis": "#c2c2c2",
        "series": {"e4b": "#257de0", "26b": "#f47230", "31b": "#00b894"},
        "good": "#0aac23", "critical": "#dc3c3d",
    },
    "dark": {
        "surface": "#191919", "ink": "#efefef", "ink2": "#9c9c9c",
        "grid": "#303030", "axis": "#474747",
        "series": {"e4b": "#338ced", "26b": "#e76624", "31b": "#00a888"},
        "good": "#0aac23", "critical": "#dc3c3d",
    },
}

MODELS = ["e4b", "26b", "31b"]
LABELS = {"e4b": "gemma4:e4b", "26b": "gemma4:26b", "31b": "gemma4:31b"}
DPI = 72
W = 8.0
TICK = 8.5
BAR_PT = 18.0
RADIUS_PT = 3.0
GAP_PT = 1.5


def new_fig(T, h):
    fig = plt.figure(figsize=(W, h), dpi=DPI)
    fig.patch.set_facecolor(T["surface"])
    return fig


def header(fig, T, title, subtitle, h):
    top = 1 - 0.30 / h
    fig.text(0.035, top, title, family="Inter SemiBold", fontsize=12.5,
             color=T["ink"], va="top")
    fig.text(0.035, top - 0.27 / h, subtitle, fontsize=9, color=T["ink2"], va="top")


def style_axes(ax, T):
    ax.set_facecolor(T["surface"])
    for side in ("top", "right", "left"):
        ax.spines[side].set_visible(False)
    ax.spines["bottom"].set_color(T["axis"])
    ax.spines["bottom"].set_linewidth(0.75)
    ax.tick_params(axis="both", length=0, colors=T["ink2"], labelsize=TICK, pad=6)
    ax.yaxis.grid(True, color=T["grid"], linewidth=0.75, linestyle="-")
    ax.xaxis.grid(False)
    ax.set_axisbelow(True)


def px_per_unit(ax):
    bb = ax.get_window_extent()
    x0, x1 = ax.get_xlim()
    y0, y1 = ax.get_ylim()
    return bb.width / abs(x1 - x0), bb.height / abs(y1 - y0)


def pt_to_x(ax, pt):
    return pt * ax.figure.dpi / 72 / px_per_unit(ax)[0]


def pt_to_y(ax, pt):
    return pt * ax.figure.dpi / 72 / px_per_unit(ax)[1]


def column(ax, xc, width, value, color, base=0.0):
    if value <= base:
        return
    ppx, ppy = px_per_unit(ax)
    r = RADIUS_PT * ax.figure.dpi / 72
    rx = min(r / ppx, width / 2)
    ry = min(r / ppy, value - base)
    k = 0.5523
    x0, x1, y0, y1 = xc - width / 2, xc + width / 2, base, value
    verts = [
        (x0, y0), (x0, y1 - ry),
        (x0, y1 - ry + k * ry), (x0 + rx - k * rx, y1), (x0 + rx, y1),
        (x1 - rx, y1),
        (x1 - rx + k * rx, y1), (x1, y1 - ry + k * ry), (x1, y1 - ry),
        (x1, y0), (x0, y0),
    ]
    codes = [Path.MOVETO, Path.LINETO,
             Path.CURVE4, Path.CURVE4, Path.CURVE4,
             Path.LINETO,
             Path.CURVE4, Path.CURVE4, Path.CURVE4,
             Path.LINETO, Path.CLOSEPOLY]
    ax.add_patch(PathPatch(Path(verts, codes), facecolor=color, edgecolor="none", zorder=3))


def tip_label(ax, T, x, y, text):
    ax.annotate(text, (x, y), xytext=(0, 4), textcoords="offset points",
                ha="center", va="bottom", fontsize=TICK, color=T["ink"], zorder=4)


def save(fig, name, theme):
    path = os.path.join(OUT, f"{name}-{theme}.svg")
    fig.savefig(path, format="svg", facecolor=fig.get_facecolor(), metadata={"Date": None})
    if PREVIEW:
        fig.savefig(os.path.join(OUT, f"{name}-{theme}.png"), dpi=144, facecolor=fig.get_facecolor())
    plt.close(fig)


def percent(v, _pos=None):
    return f"{v:.0f}%"


def chart_quality(T, theme):
    q = DATA["quality"]
    h = 4.2
    fig = new_fig(T, h)
    header(fig, T, "Output quality on a 25-page physics chapter",
           "gemma4:e4b, local GPU · share of pairs written to the dataset, hand-reviewed", h)
    ax = fig.add_axes([0.085, 0.17, 0.88, 0.53])
    style_axes(ax, T)
    ax.set_xlim(-0.6, len(q) - 0.4)
    ax.set_ylim(0, 100)
    ax.set_yticks([0, 25, 50, 75, 100])
    ax.yaxis.set_major_formatter(FuncFormatter(percent))
    ax.set_xticks(range(len(q)))
    ax.set_xticklabels([f"{s['stage']}\n{s['note']}" for s in q], linespacing=1.5)
    bw = pt_to_x(ax, BAR_PT)
    gap = pt_to_x(ax, GAP_PT)
    for i, s in enumerate(q):
        for j, (key, color) in enumerate((("clean", T["good"]), ("wrong", T["critical"]))):
            xc = i + (-1 if j == 0 else 1) * (bw / 2 + gap / 2)
            column(ax, xc, bw, s[key], color)
            tip_label(ax, T, xc, s[key], f"{s[key]:.0f}%")
    handles = [
        Line2D([0], [0], color=T["good"], lw=0, marker="s", markersize=8),
        Line2D([0], [0], color=T["critical"], lw=0, marker="s", markersize=8),
    ]
    fig.legend(handles, ["✓  Clean (fully correct)", "×  Bad (wrong, garbled or unusable)"],
               loc="upper left", bbox_to_anchor=(0.03, 1 - 0.80 / h), ncol=2,
               frameon=False, fontsize=TICK, labelcolor=T["ink2"],
               handletextpad=0.5, columnspacing=2.0)
    save(fig, "quality", theme)


def chart_models(T, theme):
    m = DATA["models"]
    h = 3.9
    fig = new_fig(T, h)
    header(fig, T, "Model comparison",
           "A100 SXM4 80GB · The Time Machine, 41 chunks · 1 worker · Ollama 0.40.21", h)
    panels = [
        ("Seconds per chunk (lower is faster)", "sec_per_chunk", lambda v: f"{v:.1f} s", 6, [0, 2, 4, 6], lambda v, p: f"{v:.0f} s"),
        ("GPU memory allocated (8 slots × 8K context)", "gpu_gib", lambda v: f"{v:.1f} GiB", 50, [0, 10, 20, 30, 40, 50], lambda v, p: f"{v:.0f}"),
    ]
    for k, (ptitle, key, fmt, ymax, yt, tickfmt) in enumerate(panels):
        left = 0.085 + k * 0.485
        ax = fig.add_axes([left, 0.12, 0.40, 0.56])
        style_axes(ax, T)
        ax.set_xlim(-0.6, 2.6)
        ax.set_ylim(0, ymax)
        ax.set_yticks(yt)
        ax.yaxis.set_major_formatter(FuncFormatter(tickfmt))
        ax.set_xticks(range(3))
        ax.set_xticklabels([LABELS[x] for x in MODELS])
        fig.text(left - 0.05, 0.75, ptitle, fontsize=9, color=T["ink"], va="bottom")
        bw = pt_to_x(ax, BAR_PT)
        for i, model in enumerate(MODELS):
            v = m[model][key]
            column(ax, i, bw, v, T["series"][model])
            tip_label(ax, T, i, v, fmt(v))
    save(fig, "models", theme)


def line_chart(T, theme, name, title, subtitle, key, ymax, yticks, ylabel, fmt):
    s = DATA["scaling"]
    h = 4.2
    fig = new_fig(T, h)
    header(fig, T, title, subtitle, h)
    ax = fig.add_axes([0.085, 0.14, 0.75, 0.56])
    style_axes(ax, T)
    ax.set_xscale("log", base=2)
    ax.set_xlim(0.85, 9.4)
    ax.set_ylim(0, ymax)
    ax.set_yticks(yticks)
    ax.xaxis.set_minor_locator(NullLocator())
    ax.set_xticks([1, 2, 4, 8])
    ax.set_xticklabels(["1 worker", "2 workers", "4 workers", "8 workers"])
    ax.set_ylabel(ylabel, fontsize=TICK, color=T["ink2"], labelpad=8)
    handles = []
    for model in MODELS:
        xs = [1, 2, 4, 8]
        ys = [s[model][str(w)][key] for w in xs]
        color = T["series"][model]
        ax.plot(xs, ys, color=color, lw=1.5, solid_capstyle="round",
                solid_joinstyle="round", zorder=3)
        ax.plot(xs, ys, lw=0, marker="o", markersize=6, markerfacecolor=color,
                markeredgecolor=T["surface"], markeredgewidth=1.5, zorder=4)
        ax.annotate(f"{LABELS[model]}  {fmt(ys[-1])}", (8, ys[-1]), xytext=(9, 0),
                    textcoords="offset points", ha="left", va="center",
                    fontsize=TICK, color=T["ink"], annotation_clip=False)
        handles.append(Line2D([0], [0], color=color, lw=1.5, marker="o", markersize=6,
                              markerfacecolor=color, markeredgewidth=0))
    fig.legend(handles, [LABELS[x] for x in MODELS], loc="upper left",
               bbox_to_anchor=(0.03, 1 - 0.80 / h), ncol=3, frameon=False,
               fontsize=TICK, labelcolor=T["ink2"], handlelength=1.8,
               handletextpad=0.5, columnspacing=2.0)
    save(fig, name, theme)


def chart_titles(T, theme):
    t = DATA["titles"]
    h = 3.9
    fig = new_fig(T, h)
    header(fig, T, "Questions that echo the raw file name",
           "Share of questions containing “timemachine” (from timemachine.pdf) · 4 runs per model, ~650 questions each", h)
    ax = fig.add_axes([0.085, 0.12, 0.88, 0.60])
    style_axes(ax, T)
    ax.set_xlim(-0.6, 2.6)
    ax.set_ylim(0, 100)
    ax.set_yticks([0, 25, 50, 75, 100])
    ax.yaxis.set_major_formatter(FuncFormatter(percent))
    ax.set_xticks(range(3))
    ax.set_xticklabels([LABELS[x] for x in MODELS])
    bw = pt_to_x(ax, BAR_PT)
    for i, model in enumerate(MODELS):
        v = t[model]["pct"]
        column(ax, i, bw, v, T["series"][model])
        tip_label(ax, T, i, v, f"{v:.0f}%" if v >= 10 else f"{v:.1f}%")
    save(fig, "titles", theme)


def chart_drops(T, theme):
    d = DATA["drops"]
    h = 3.9
    fig = new_fig(T, h)
    header(fig, T, "Pairs dropped by the quality filters",
           "A100 SXM4 80GB · 5 runs per model, ~790 pairs each · 19 of 2,361 pairs dropped overall (0.8%)", h)
    ax = fig.add_axes([0.085, 0.12, 0.88, 0.60])
    style_axes(ax, T)
    ax.set_xlim(-0.6, 2.6)
    ax.set_ylim(0, 2)
    ax.set_yticks([0, 0.5, 1, 1.5, 2])
    ax.yaxis.set_major_formatter(FuncFormatter(lambda v, p: f"{v:g}%"))
    ax.set_xticks(range(3))
    ax.set_xticklabels([LABELS[x] for x in MODELS])
    bw = pt_to_x(ax, BAR_PT)
    for i, model in enumerate(MODELS):
        v = d[model]["pct"]
        column(ax, i, bw, v, T["series"][model])
        tip_label(ax, T, i, v, f"{v:.1f}%")
    save(fig, "drops", theme)


for theme, T in THEMES.items():
    chart_quality(T, theme)
    chart_models(T, theme)
    line_chart(T, theme, "throughput", "Throughput vs. worker count",
               "A100 SXM4 80GB · The Time Machine, 41 chunks · OLLAMA_NUM_PARALLEL=8 · model load time excluded",
               "chunks_per_min", 100, [0, 25, 50, 75, 100], "chunks per minute",
               lambda v: f"{v:.1f}/min")
    line_chart(T, theme, "latency", "Per-request latency vs. worker count",
               "Median seconds for one chunk's request · same runs as above",
               "median_latency", 25, [0, 5, 10, 15, 20, 25], "seconds per request (median)",
               lambda v: f"{v:.1f} s")
    chart_titles(T, theme)
    chart_drops(T, theme)

print("done")
