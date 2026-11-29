#!/bin/sh
# Build the ath10k modules, install ath10k_snoc on the phone, reboot and wait for Wi-Fi.
set -e
cd "$(dirname "$0")/../.."
sh devtools/kbuild/build.sh modules | tail -1 | grep -q KDONE
docker run --rm -v /Volumes/NuraBuild:/b:ro -v "$PWD/out/crashfix":/o nura-kbuild llvm-strip --strip-debug -o /o/ath10k_snoc.ko /b/out-7.0/drivers/net/wireless/ath/ath10k/ath10k_snoc.ko
zstd -qf out/crashfix/ath10k_snoc.ko -o out/crashfix/ath10k_snoc.ko.zst
G8X_USER=user out/probes/g8x 'cat > /var/tmp/ath10k_snoc.new.ko.zst' < out/crashfix/ath10k_snoc.ko.zst
G8X_USER=user out/probes/g8x 'sudo install -m644 -o root -g root /var/tmp/ath10k_snoc.new.ko.zst /lib/modules/7.0.0-sm8150/kernel/drivers/net/wireless/ath/ath10k/ath10k_snoc.ko.zst && sync && sudo systemd-run --on-active=2 systemctl reboot' </dev/null
for i in $(seq 1 36); do sleep 5; r=$(G8X_USER=user out/probes/g8x 'u=$(cut -d. -f1 /proc/uptime); [ $u -lt 220 ] && ip -4 -o addr show wlan0 | grep -q inet && echo $u' </dev/null 2>/dev/null) || r=; [ -n "$r" ] && { echo "up, uptime $r"; exit 0; }; done
echo "no Wi-Fi after reboot"; exit 1
