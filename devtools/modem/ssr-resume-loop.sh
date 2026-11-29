#!/bin/sh
# Reproduce the modem watchdog after resume: suspend (through systemd-sleep, so the hooks run) with
# an RTC wake, repeatedly; stop at the FIRST modem crash (a second suspend during the recovery can
# hang the phone). Run on the phone as root:  sh ssr-resume-loop.sh [cycles] [suspend_s]
n=${1:-30}; s=${2:-15}; log=/var/tmp/ssr-loop.log
sysctl -qw kernel.panic_on_oops=1 kernel.panic=10 kernel.softlockup_panic=1 kernel.hung_task_panic=1
echo "start $(date +%T) cycles=$n suspend=${s}s hook=$(md5sum /usr/lib/systemd/system-sleep/nura-wifi-sleep | cut -c1-8)" >> $log
i=1
while [ $i -le $n ]; do
	c0=$(dmesg | grep -c "crash detected in modem")
	echo 0 > /sys/class/rtc/rtc0/wakealarm; echo +$s > /sys/class/rtc/rtc0/wakealarm
	echo "cycle $i suspend $(date +%T)" >> $log; sync
	/usr/lib/systemd/systemd-sleep suspend
	w=0
	while [ $w -lt 25 ]; do
		sleep 1; w=$((w+1))
		[ $(dmesg | grep -c "crash detected in modem") -gt $c0 ] && break
		[ $w -ge 8 ] && { [ -n "$NOWIFI" ] || ip -4 -o addr show wlan0 | grep -q inet; } && break
	done
	if [ $(dmesg | grep -c "crash detected in modem") -gt $c0 ]; then
		echo "cycle $i CRASH" >> $log
		dmesg | grep -B3 -A6 "watchdog received\|fatal error received" | tail -14 >> $log; sync
		exit 1
	fi
	echo "cycle $i ok wifi_after=${w}s" >> $log; sync
	i=$((i+1))
done
echo "done: no crash in $n cycles" >> $log
