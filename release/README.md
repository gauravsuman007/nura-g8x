# Nura on the LG G8x ThinQ: phone calls release

Images and packages built by GitHub Actions from
https://github.com/gauravsuman007/nura-g8x (`.github/workflows/images.yml`).
No vendor firmware is included: on first boot `nura-firmware-loader` copies
LG's firmware from the phone's own partitions (modem, vendor, dsp, sns).

New in this release:

- **Voice calls with audio both ways** (earpiece and microphone) on 2G/3G:
  the ADSP voice drivers (q6voice, from the sdm845-mainline voice series as
  ported to the SM8150 Surface Duo), a "Voice Call" audio profile used by
  Calls, and a q6voiced fix that starts the microphone stream. 4G calls
  (VoLTE) and Wi-Fi calling are not supported yet.
- **Mobile data fixed**: the first data connection crashed the kernel
  (IPA v4.1 channel/endpoint swap; affects v2026.11.28.2). Set it up in
  Settings > Mobile Network: turn on Mobile Data and pick your APN once.
- ModemManager switches a modem left in calls-only mode to calls + data
  (no LTE or data before); GNOME Settings now keeps the Mobile Data switch on
  after the first APN pick (it saved autoconnect off before).
- **Readable minimum brightness**: the lowest backlight level looked black, and
  automatic brightness went there in a dark room.
- GPU score back to its baseline (teo idle governor), camera stream fixes
  (an instant back-to-back reopen can still hang, known issue).

Known issue: after resuming from sleep the modem firmware can crash, and on
this phone that may reset it (also in earlier releases).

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
- Fingerprint, calls and SMS are not supported yet
- One external monitor; 4K only at 30 Hz when the dock also carries USB 3
- About one boot in five may start without sound (known SLIMbus start race);
  a reboot fixes it

This is community bring-up work, tested on one phone. Use at your own risk.
