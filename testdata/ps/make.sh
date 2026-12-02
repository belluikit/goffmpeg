#!/bin/sh
# MPEG-2 and MP2 in an MPEG-PS, as a DVD has them, for seeks that land the
# audio on half a frame (#120).
set -e
cd "$(dirname "$0")"
ffmpeg -v error -y -f lavfi -i testsrc2=s=160x120:r=25:d=6 -f lavfi -i sine=frequency=440:sample_rate=48000:duration=6 \
	-c:v mpeg2video -q:v 25 -g 12 -bf 2 -pix_fmt yuv420p -c:a mp2 -b:a 96k -bitexact -f mpeg dvd.mpg
