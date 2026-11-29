# Nura on the LG G8x ThinQ: Wi-Fi recovery release

Images and packages built by GitHub Actions from
https://github.com/gauravsuman007/nura-g8x (`.github/workflows/images.yml`).
No vendor firmware is included: on first boot `nura-firmware-loader` copies
LG's firmware from the phone's own partitions (modem, vendor, dsp, sns).

New in this release (kernel r17):

- **Wi-Fi comes back after a modem restart.** The Wi-Fi firmware runs on the
  modem; if the modem restarted (for example after a crash), Wi-Fi could stay
  dead until a reboot. Tested with deliberately triggered modem crashes.

Known issue, still open: just after waking from sleep, the modem firmware can
crash, internal storage can hang or a CPU can lock up. The phone may then
freeze or reset. It is intermittent and the cause is unknown. 4G calls (VoLTE)
and Wi-Fi calling do not work.

New in the previous release (v2026.11.28.3): voice calls with audio both ways
on 2G/3G, working mobile data, and a readable minimum brightness.

Included from earlier releases: USB-C docks with DisplayPort alt mode and
docked desktop, all three cameras, microphone, speakers, gyroscope,
haptics, flash LED, NFC, battery charge limit with hold, optional
Assistant-key helpers.

## Fresh install (replaces everything in userdata)

You need an unlocked bootloader and `fastboot`. Back up the phone first.

```
xz -d nura-lg-mh2lm-userdata.img.xz
fastboot getvar current-slot                     # a or b
fastboot flash boot_b nura-lg-mh2lm-boot.img     # use the active slot from above
fastboot flash userdata nura-lg-mh2lm-userdata.img
fastboot reboot
```

Log in as `user` with password `147147` and change it right away
(`passwd`). The first boot copies the firmware from the phone's own
partitions and then reboots once by itself (about a minute), so Wi-Fi, sensors
and audio come up on the second boot.
The LG bootloader cannot switch slots (`fastboot --set-active` is an unknown
command), so always flash the slot that is already active. A 30 s hardware
watchdog resets the phone if it ever hangs (the power button cannot).

## Upgrade an existing Nura install

Copy the three `.apk` files and `nura-ci.rsa.pub` to the phone, then:

```
sudo cp nura-ci.rsa.pub /etc/apk/keys/
sudo apk add ./linux-nura-lg-mh2lm-*.apk ./device-lg-mh2lm-*.apk ./nura-g8x-tweaks-*.apk
```

`apk` rebuilds the boot image; flash it if your setup does not do that
itself (`/boot/boot.img` to `boot_<slot>`).

## Known limits

- The ambient light sensor stops after a suspend until the next reboot
  (auto-brightness then stays put); proximity and motion sensors keep working
- SMS is untested; see above for calls
- One external monitor; 4K only at 30 Hz when the dock also carries USB 3
- About one boot in five may start without sound (known SLIMbus start race);
  a reboot fixes it

This is community bring-up work, tested on one phone. Use at your own risk.
