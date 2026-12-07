"""Puts record.sh's two recordings side by side, at the speed they happened.

Usage: compose.py <rec dir> <out.gif|out.webp>

<rec dir> holds terminal.mp4 (vhs), app.mkv (wf-recorder) and three wall
clock times: started (the command began), finished (the prompt came back)
and app-started (wf-recorder began). The frame where the terminal last
changes is the prompt coming back, which ties the terminal's time to the wall
clock; the window then starts at app-started on that same clock. Nothing is
sped up: before the display exists the right half is empty, and after kago
closes it the window's last frame stays.
"""
import os, subprocess, sys

from PIL import Image, ImageChops

TERM_W, H = 720, 600   # demo.tape's size
APP_W = 960            # the 1280x800 display, scaled to H
FPS = 15
SCALE = 1.0            # of the composed 1680x600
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


def main():
    rec, out = sys.argv[1], sys.argv[2]
    term, app = os.path.join(rec, "terminal.mp4"), os.path.join(rec, "app.mkv")
    started, finished, app_started = (read(os.path.join(rec, n)) for n in ("started", "finished", "app-started"))
    back = last_change(term)
    # Terminal time = wall clock - offset.
    offset = finished - back
    app_at = app_started - offset
    # The animation opens with the command already typed: the typing before
    # it is cut, not sped up.
    lead = max(0.0, started - offset - 0.6)
    print(f"command ran {finished - started:.2f} s; prompt back at {back:.2f} s of the terminal; "
          f"window recording starts at {app_at:.2f} s")
    duration = float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0",
                                     term], check=True, capture_output=True, text=True).stdout)
    label = os.path.join(rec, "label.txt")
    with open(label, "w") as f:
        f.write("kago's headless display")
    w, h = round((TERM_W + APP_W) * SCALE / 2) * 2, round(H * SCALE / 2) * 2
    graph = (
        f"color=c=0x11111b:s={TERM_W + APP_W}x{H}:r={FPS}:d={duration:.3f}[bg];"
        f"[0:v]fps={FPS}[term];"
        f"[1:v]scale={APP_W}:{H}:flags=lanczos,setpts=PTS-STARTPTS+{app_at:.3f}/TB,fps={FPS}[app];"
        # Until kago starts its display, the right half says what will be there.
        f"[bg]drawtext=fontfile={FONT}:textfile={label}:fontcolor=0x6c7086:fontsize=26:"
        f"x={TERM_W}+({APP_W}-tw)/2:y=(h-th)/2[bgt];"
        f"[bgt][term]overlay=0:0[a];"
        f"[a][app]overlay={TERM_W}:0:eof_action=repeat,scale={w}:{h}:flags=lanczos,"
        f"trim=start={lead:.3f},setpts=PTS-STARTPTS"
    )
    if out.endswith(".gif"):
        graph += ",split[x][y];[x]palettegen=max_colors=256:stats_mode=diff[p];[y][p]paletteuse=dither=sierra2_4a:diff_mode=rectangle"
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", term, "-i", app, "-filter_complex", graph, "-t",
                        f"{duration:.3f}", out], check=True)
    else:
        # ffmpeg's animated WebP loses the frame times, so Pillow writes it:
        # a frame equal to the one before adds its time to that one.
        raw = subprocess.run(["ffmpeg", "-v", "error", "-i", term, "-i", app, "-filter_complex", graph, "-t",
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
