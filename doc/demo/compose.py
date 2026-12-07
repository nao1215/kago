"""Puts record.sh's recordings together in one animation, at the speed they happened.

Usage: compose.py <rec dir> <out.gif|out.webp>

<rec dir> holds terminal.mp4 (vhs), one app-N.mkv per scenario display
(wf-recorder) with its app-N.started wall clock time, and two more wall
clock times: started (the command began) and finished (the prompt came
back). The frame where the terminal last changes is the prompt coming back,
which ties the terminal's time to the wall clock. Below the terminal is a 2x2
grid, one cell per scenario running at once: a recording takes the first
cell free once its window shows and keeps it until the window closes, then
its last frame stays until the next window takes the cell. Nothing is sped
up.
"""
import glob, os, subprocess, sys

from PIL import Image, ImageChops

TERM_W, H = 1160, 540  # demo.tape's size
# The animation is a band of the terminal on top, as wide as its longest
# line (the tally) and as tall as its six lines, over a 2x2 grid of the
# displays, so it stays narrow enough to read on a phone.
BAND_W, BAND_H = 1084, 202
CELL_W, CELL_H = BAND_W // 2, 339  # a 1280x800 display, four to the grid
GAP = 2                # dark border around each cell
FPS = 15
SCALE = 1.0            # of the composed 1084x880
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"


def read(path):
    with open(path) as f:
        return float(f.read().strip())


def frames(video):
    """Yields (time, image) for every frame of the terminal recording."""
    out = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "frame=pts_time",
                          "-of", "csv=p=0", video], check=True, capture_output=True, text=True).stdout
    times = [float(t.strip(",")) for t in out.split()]
    raw = subprocess.run(["ffmpeg", "-v", "error", "-i", video, "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
                         check=True, capture_output=True).stdout
    size = TERM_W * H * 3
    for i, t in enumerate(times[: len(raw) // size]):
        yield t, Image.frombytes("RGB", (TERM_W, H), raw[i * size:(i + 1) * size])


def last_change(video):
    """The time of the first frame of the terminal's final, unchanging state."""
    last, at = None, 0.0
    for t, im in frames(video):
        if last is not None:
            box = ImageChops.difference(last, im).point(lambda v: 255 if v > 48 else 0).getbbox()
            if box is not None:
                at = t
        last = im
    return at


def length(video):
    return float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0",
                                 video], check=True, capture_output=True, text=True).stdout)


def shown(video):
    """The start of the first and the end of the last frame that show a
    window: before the application maps it and after kago closes it, the
    compositor draws only its empty background."""
    out = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "frame=pts_time",
                          "-of", "csv=p=0", video], check=True, capture_output=True, text=True).stdout
    times = [float(t.strip(",")) for t in out.split()]
    raw = subprocess.run(["ffmpeg", "-v", "error", "-i", video, "-vf", "scale=64:40", "-fps_mode", "passthrough", "-f", "rawvideo",
                          "-pix_fmt", "gray", "-"], check=True, capture_output=True).stdout
    size, drawn = 64 * 40, []
    for i in range(min(len(times), len(raw) // size)):
        frame = raw[i * size:(i + 1) * size]
        if max(frame) - min(frame) > 24:
            drawn.append(i)
    if not drawn:
        return 0.0, length(video)
    last = drawn[-1]
    return times[drawn[0]], times[last + 1] if last + 1 < len(times) else length(video)


def cells(rec):
    """Returns [video, start, cell, until, skip, span] per display recording:
    the wall clock time its window first shows, the grid cell, when the next
    recording takes that cell (or None), and the seconds of the recording
    before the window shows and while it does."""
    found = []
    for video in glob.glob(os.path.join(rec, "app-*.mkv")):
        recorded = read(video[:-len(".mkv")] + ".started")
        first, last = shown(video)
        found.append((recorded + first, recorded + last, first, last - first, video))
    found.sort()
    free = [float("-inf")] * 4   # when each cell's recording ends
    placed = []
    for start, end, skip, span, video in found:
        idle = [i for i in range(4) if free[i] <= start + 0.05]
        cell = idle[0] if idle else min(range(4), key=lambda i: free[i])
        free[cell] = end
        placed.append([video, start, cell, None, skip, span])
    for i, p in enumerate(placed):
        later = [q[1] for q in placed[i + 1:] if q[2] == p[2]]
        p[3] = later[0] if later else None
    return placed


def main():
    rec, out = sys.argv[1], sys.argv[2]
    term = os.path.join(rec, "terminal.mp4")
    started, finished = (read(os.path.join(rec, n)) for n in ("started", "finished"))
    back = last_change(term)
    # Terminal time = wall clock - offset.
    offset = finished - back
    placed = cells(rec)
    # The animation opens with the command already typed: the typing before
    # it is cut, not sped up.
    lead = max(0.0, started - offset - 0.6)
    print(f"command ran {finished - started:.2f} s; prompt back at {back:.2f} s of the terminal; "
          f"{len(placed)} displays, the first at {placed[0][1] - offset:.2f} s")
    duration = length(term)
    label = os.path.join(rec, "label.txt")
    with open(label, "w") as f:
        f.write("kago's headless displays")
    full_w, full_h = BAND_W, BAND_H + 2 * CELL_H
    w, h = round(full_w * SCALE / 2) * 2, round(full_h * SCALE / 2) * 2
    graph = (
        f"color=c=0x11111b:s={full_w}x{full_h}:r={FPS}:d={duration:.3f}[bg];"
        f"[0:v]crop={BAND_W}:{BAND_H}:0:0,fps={FPS}[term];"
        # Until kago starts a display, the grid says what will be there.
        f"[bg]drawtext=fontfile={FONT}:textfile={label}:fontcolor=0x6c7086:fontsize=26:"
        f"x=(w-tw)/2:y={BAND_H}+({2 * CELL_H}-th)/2:enable='lt(t,{placed[0][1] - offset:.3f})'[bgt];"
        f"[bgt][term]overlay=0:0[v0];"
    )
    for i, (video, start, cell, until, skip, span) in enumerate(placed):
        at = start - offset
        x, y = (cell % 2) * CELL_W + GAP, BAND_H + (cell // 2) * CELL_H + GAP
        enable = f"gte(t,{at:.3f})" + (f"*lt(t,{until - offset:.3f})" if until is not None else "")
        graph += (f"[{i + 1}:v]scale={CELL_W - 2 * GAP}:{CELL_H - 2 * GAP}:flags=lanczos,"
                  f"trim=start={skip:.3f}:end={skip + span:.3f},setpts=PTS-STARTPTS+{at:.3f}/TB,fps={FPS},"
                  # The last frame stays until the next scenario takes the cell.
                  f"tpad=stop_mode=clone:stop_duration={duration:.3f}[a{i}];"
                  f"[v{i}][a{i}]overlay={x}:{y}:enable='{enable}'[v{i + 1}];")
    graph += (f"[v{len(placed)}]scale={w}:{h}:flags=lanczos,"
              f"trim=start={lead:.3f},setpts=PTS-STARTPTS")
    inputs = ["-i", term]
    for video, *_ in placed:
        inputs += ["-i", video]
    if out.endswith(".gif"):
        graph += ",split[x][y];[x]palettegen=max_colors=256:stats_mode=diff[p];[y][p]paletteuse=dither=sierra2_4a:diff_mode=rectangle"
        subprocess.run(["ffmpeg", "-v", "error", "-y", *inputs, "-filter_complex", graph, "-t",
                        f"{duration:.3f}", out], check=True)
    else:
        # ffmpeg's animated WebP loses the frame times, so Pillow writes it:
        # a frame equal to the one before adds its time to that one.
        raw = subprocess.run(["ffmpeg", "-v", "error", *inputs, "-filter_complex", graph, "-t",
                              f"{duration:.3f}", "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
                             check=True, capture_output=True).stdout
        size, shown, durations = w * h * 3, [], []
        for i in range(len(raw) // size):
            im = Image.frombytes("RGB", (w, h), raw[i * size:(i + 1) * size])
            if shown and ImageChops.difference(shown[-1], im).getbbox() is None:
                durations[-1] += 1000 / FPS
                continue
            shown.append(im)
            durations.append(1000 / FPS)
        shown[0].save(out, save_all=True, append_images=shown[1:], duration=[round(d) for d in durations],
                      loop=0, quality=80, method=6)
    print(f"{out}: {w}x{h}, {duration - lead:.1f} s, {os.path.getsize(out) / 1e6:.2f} MB")


if __name__ == "__main__":
    main()
