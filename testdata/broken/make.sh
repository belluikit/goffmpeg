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
