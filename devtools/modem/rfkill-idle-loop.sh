#!/bin/sh
# Control for ssr-resume-loop.sh: the same Wi-Fi off / on, with idle time and NO suspend.
# Run on the phone as root:  sh rfkill-idle-loop.sh [cycles] [off_s]
n=${1:-30}; s=${2:-8}; log=/var/tmp/rfkill-loop.log
echo "start $(date +%T) cycles=$n off=${s}s" >> $log
i=1
while [ $i -le $n ]; do
	c0=$(dmesg | grep -cE "crash detected in modem|pwr ctrl cmd 0x1. .*timeout")
	echo "cycle $i" >> $log; sync
	rfkill block wlan; sleep $s; rfkill unblock wlan
	w=0
	while [ $w -lt 25 ]; do
		sleep 1; w=$((w+1))
		[ $w -ge 6 ] && ip -4 -o addr show wlan0 | grep -q inet && break
	done
	[ $(dmesg | grep -cE "crash detected in modem|pwr ctrl cmd 0x1. .*timeout") -gt $c0 ] && { echo "cycle $i FAIL" >> $log; exit 1; }
	echo "cycle $i ok wifi_after=${w}s" >> $log; sync
	i=$((i+1))
done
echo done >> $log
