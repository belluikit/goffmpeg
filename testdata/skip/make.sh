#!/bin/sh
# sample_stream.mp4's packets (H.264 with a keyframe every second, and AAC) in
# the containers SkipTo is tested in.
set -e
cd "$(dirname "$0")"
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact sample.mkv
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact sample.ts
ffmpeg -v error -y -i ../sample_stream.mp4 -c copy -bitexact -movflags +frag_keyframe+empty_moov frag.mp4

# For Seek (#118): MPEG-TS whose timestamps wrap and so start below 0, and whose
# audio starts before its video; a keyframe every 5 s, over 12 s, with B-frames,
# in an MPEG-TS and an MPEG-PS; and an MPEG-TS whose video is 2 s long, and whose
# audio starts at 600 s.
ffmpeg -v error -y -i ../sample_stream.mp4 -t 4 -c copy -bitexact -output_ts_offset 95440.5 wrap.ts
ffmpeg -v error -y -itsoffset 0.6 -i ../sample_stream.mp4 -i ../sample_stream.mp4 -t 2.5 -map 0:v -map 1:a -c copy -bitexact late.ts
video="-f lavfi -i testsrc2=s=160x120:r=10:d=12"
audio="-f lavfi -i sine=frequency=440:sample_rate=44100:duration=12"
ffmpeg -v error -y $video $audio -c:v libx264 -crf 35 -bf 2 -g 50 -keyint_min 50 -sc_threshold 0 -pix_fmt yuv420p -c:a aac -b:a 32k -bitexact gop5.ts
ffmpeg -v error -y $video -r 25 -c:v mpeg2video -q:v 12 -bf 2 -g 125 -sc_threshold 1000000000 -pix_fmt yuv420p -bitexact -f mpeg gop5.mpg
ffmpeg -v error -y -f lavfi -i testsrc2=s=160x120:r=10:d=2 -itsoffset 600 -f lavfi -i sine=frequency=440:sample_rate=44100:duration=6 \
	-c:v libx264 -crf 35 -pix_fmt yuv420p -c:a aac -b:a 32k -max_interleave_delta 0 -bitexact gap.ts

# For #119: x264's periodic intra refresh, over 12 s, with B-frames, in an
# MPEG-TS, a Matroska and an MP4. x264 marks a recovery point as a keyframe
# every 1.2 to 1.4 s, and each one's pictures are right 10 reference pictures
# on, some after the next keyframe.
ffmpeg -v error -y $video $audio -c:v libx264 -crf 35 -bf 2 -x264-params intra-refresh=1:keyint=12 -pix_fmt yuv420p -c:a aac -b:a 32k -bitexact ir.ts
ffmpeg -v error -y -i ir.ts -c copy -bitexact ir.mkv
ffmpeg -v error -y -i ir.ts -c copy -bitexact ir.mp4

# For #130: an MPEG-TS whose only keyframe is its first picture, at 1.4 s, one
# picture a second for 620 s, with audio over its last 40 s. The tables are
# written rarely, to keep it small.
ffmpeg -v error -y -f lavfi -i testsrc2=s=64x48:r=1:d=620 -itsoffset 580 -f lavfi -i sine=frequency=440:sample_rate=8000:duration=40 \
	-c:v libx264 -crf 40 -g 100000 -keyint_min 100000 -sc_threshold 0 -bf 0 -pix_fmt yuv420p -c:a aac -ac 1 -b:a 8k \
	-pat_period 1000 -sdt_period 1000 -bitexact onekey.ts

# For #136: ir's intra refresh at 96x32, without audio. Under 64 px on a side,
# Android decodes it with c2.android.avc, which gives no picture after a seek
# to one of its recovery points.
ffmpeg -v error -y -f lavfi -i testsrc2=s=96x32:r=10:d=12 -c:v libx264 -crf 35 -bf 2 -x264-params intra-refresh=1:keyint=12 -pix_fmt yuv420p -bitexact ir96x32.mkv
