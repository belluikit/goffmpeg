#!/bin/sh
# sample_stream.mp4's video as a raw H.264 stream, whose pictures have no
# timestamps (#121).
set -e
cd "$(dirname "$0")"
ffmpeg -v error -y -i ../sample_stream.mp4 -an -c:v copy -bsf:v h264_mp4toannexb sample.h264
# And an MPEG-PS of MPEG-2 whose last picture has no timestamp.
ffmpeg -v error -y -f lavfi -i testsrc2=s=160x120:r=10:d=2 -r 25 -c:v mpeg2video -q:v 12 -bf 2 -g 125 \
	-sc_threshold 1000000000 -pix_fmt yuv420p -bitexact -f mpeg untimed.mpg
