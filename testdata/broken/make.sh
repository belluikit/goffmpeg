#!/bin/sh
# sample_stream.mp4 with packets that do not decode (#120), made with FFmpeg's
# noise bitstream filter: its audio from 1 s on, with its video intact; and
# all of the video of its first second, with its audio intact.
set -e
cd "$(dirname "$0")"
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bsf:a 'noise=amount=if(gte(pts*tb\,1)\,1\,0)' -bitexact audio.mp4
ffmpeg -v error -y -i ../sample_stream.mp4 -t 1 -c copy -bsf:v 'noise=amount=1' -bitexact video.mp4
# The last 3 pictures of its first second; and two in every three of its
# pictures after the first.
ffmpeg -v error -y -i ../sample_stream.mp4 -t 1 -c copy -bsf:v 'noise=amount=if(gte(n\,22)\,1\,0)' -bitexact tail.mp4
ffmpeg -v error -y -i ../sample_stream.mp4 -an -c copy -bsf:v 'noise=amount=if(gte(n\,1)*mod(n\,3)\,1\,0)' -bitexact thirds.mp4
# VP9 whose first 3 pictures, then all 80 pictures, have their frame marker
# zeroed, which FFmpeg's vp9 rejects as invalid data: for the packets
# MediaCodec refused, sent again to the software decoder (#124). The first has
# a keyframe every 10 pictures, so 50 of its 60 decode. The webm muxer packs
# its 3 damaged pictures, which it cannot tell are shown, into one packet with
# the 4th: the shape that made Next fail on a phone, where one picture to a
# packet did not. For the second it is told not to: 80 hidden pictures are too
# many for one packet.
zero_markers() { # zero_markers <in.ivf> <out.ivf> <how many pictures>
	python3 -I -c '
import struct, sys
b = bytearray(open(sys.argv[1], "rb").read())
i, n = struct.unpack_from("<H", b, 6)[0], 0
while i + 12 <= len(b) and n < int(sys.argv[3]):
	b[i + 12] = 0
	i += 12 + struct.unpack_from("<I", b, i)[0]
	n += 1
open(sys.argv[2], "wb").write(b)' "$@"
}
vp9='-c:v libvpx-vp9 -profile:v 0 -pix_fmt yuv420p -g 10 -keyint_min 10 -auto-alt-ref 0 -lag-in-frames 0 -threads 1 -bitexact'
ffmpeg -v error -y -f lavfi -i testsrc2=s=320x240:r=30 -frames:v 60 $vp9 -b:v 150k start.ivf
ffmpeg -v error -y -f lavfi -i color=gray:s=320x240:r=30 -frames:v 80 $vp9 all.ivf
zero_markers start.ivf start0.ivf 3
zero_markers all.ivf all0.ivf 80
ffmpeg -v error -y -i start0.ivf -c copy -bitexact vp9_start.webm
ffmpeg -v error -y -i all0.ivf -c copy -fflags -autobsf -bitexact vp9_all.webm
rm start.ivf all.ivf start0.ivf all0.ivf
