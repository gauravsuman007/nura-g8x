#!/bin/sh
# Wi-Fi must come back after a modem restart (injected crash, safe since kernel patch 0014).
# Run on the phone as root. Cases: modem crashes with Wi-Fi off, turned on after N seconds; and with Wi-Fi up.
wifi_wait() { w=0; while [ $w -lt 45 ]; do ip -4 -o addr show wlan0 | grep -q inet && { echo "wifi up after ${w}s"; return 0; }; sleep 1; w=$((w+1)); done; return 1; }
crash() { echo 1 > /sys/kernel/debug/remoteproc/remoteproc1/crash; }
fail=0
wifi_wait >/dev/null || { echo "FAIL: no Wi-Fi to begin with"; exit 1; }
for d in 2 4 12; do
	rfkill block wlan; sleep 3; crash; sleep $d; rfkill unblock wlan
	if wifi_wait; then echo "PASS off, on ${d}s after crash"; else echo "FAIL off, on ${d}s after crash"; fail=1; break; fi
	sleep 8
done
if [ $fail = 0 ]; then
	for i in 1 2; do
		crash; sleep 15
		if wifi_wait; then echo "PASS crash with Wi-Fi up ($i)"; else echo "FAIL crash with Wi-Fi up ($i)"; fail=1; break; fi
		sleep 8
	done
fi
# and a normal off / on afterwards
rfkill block wlan; sleep 3; rfkill unblock wlan; wifi_wait && echo "PASS plain off/on" || { echo "FAIL plain off/on"; fail=1; }
dmesg | grep -cE "Service connect timeout|config request rejected|timed out waiting for the firmware" | sed 's/^/driver start errors: /'
exit $fail
