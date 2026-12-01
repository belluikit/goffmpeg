#!/bin/sh
# sample_stream.mp4's packets (H.264 with a keyframe every second, and AAC) in
# the containers SkipTo is tested in.
set -e
cd "$(dirname "$0")"
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact sample.mkv
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact sample.ts
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact -movflags +frag_keyframe+empty_moov frag.mp4
