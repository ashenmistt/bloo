#!/bin/sh
# Turn a `bloo -demo NAME -dump DIR` directory into DIR/sheet.png and
# DIR/demo.mp4, composited over a background the way the desktop would.
#
#   scripts/demo-render.sh DIR [BACKGROUND]
#
# Environment: FROM, TO (frame range), COLS, ROWS (sheet grid), SLOW (mp4
# slowdown, e.g. 4), CROP (w:h:x:y in frame pixels, sheet only).
set -eu
dir=$1
bg=${2:-}
from=${FROM:-0}
last=$(($(ls "$dir" | grep -c '^frame_.*\.png$') - 1))
to=${TO:-$last}
[ "$to" -le "$last" ] || to=$last
cols=${COLS:-4}
rows=${ROWS:-4}
slow=${SLOW:-1}
count=$((to - from + 1))
every=$(((count + cols * rows - 1) / (cols * rows)))

size=$(ffprobe -v error -select_streams v -show_entries stream=width,height -of csv=p=0:s=x "$dir/frame_0000.png")
w=${size%x*}
h=${size#*x}

if [ -n "$bg" ]; then
	set -- -loop 1 -framerate 120 -i "$bg"
else
	set -- -f lavfi -i "gradients=s=${w}x${h}:c0=0x3b5b8c:c1=0xd98a5b:x0=0:y0=0:x1=$w:y1=$h:r=120:speed=0.00001"
fi

# The dumped pixels are premultiplied even though PNG says otherwise.
over="[0:v]scale=$w:$h:force_original_aspect_ratio=increase,crop=$w:$h,format=gbrp[b];
[1:v]format=gbrap,split[c][a];[a]alphaextract,format=gray,negate,format=gbrp[k];[c]format=gbrp[f];
[b][k]blend=all_mode=multiply[d];[d][f]blend=all_mode=addition:shortest=1"

ffmpeg -v error -y "$@" -framerate 120 -start_number "$from" -i "$dir/frame_%04d.png" -frames:v 1 -filter_complex \
	"$over,trim=end_frame=$count,select=not(mod(n\\,$every)),crop=${CROP:-$w:$h:0:0},scale=640:-2:flags=area,tile=${cols}x$rows:padding=8" \
	"$dir/sheet.png"
ffmpeg -v error -y "$@" -framerate 120 -start_number "$from" -i "$dir/frame_%04d.png" -filter_complex \
	"$over,trim=end_frame=$count,setpts=$slow*PTS,scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p" \
	-r 120 -frames:v $((count * slow)) -c:v libx264 -crf 14 -preset fast -movflags +faststart "$dir/demo.mp4"
echo "$dir/sheet.png: frames $from to $to, every $every; $dir/demo.mp4: $count frames at 1/${slow} speed"
