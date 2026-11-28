#!/bin/sh
# Phone side: reopen the three cameras back to back and count captures with no frames.
# Usage: camera-reopen.sh [rounds] [time limit in s]. Prints one line per round, then DONE.
rounds=${1:-12}; limit=${2:-240}; end=$(($(date +%s) + limit)); fails=0; total=0
irqs() { awk '/isp_msm_vfe0/ {s=0; for(i=2;i<=9;i++) s+=$i; print s}' /proc/interrupts; }
r=0
while [ $r -lt $rounds ] && [ $(date +%s) -lt $end ]; do
	r=$((r+1)); line="round $r:"
	for c in 3 1 2; do
		a=$(irqs); n=$(timeout 15 cam -c$c --capture=15 -s width=1280,height=720,pixelformat=BGR888 2>&1 | grep -c seq); b=$(irqs)
		total=$((total+1)); [ "$n" -lt 15 ] && fails=$((fails+1))
		line="$line cam$c=$n/$((b-a))irq"
	done
	echo "$line"
done
echo "DONE fails=$fails of $total"
