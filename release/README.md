# Nura on the LG G8x ThinQ: modem crash after sleep fixed

Images and packages built by GitHub Actions from
https://github.com/gauravsuman007/nura-g8x (`.github/workflows/images.yml`).
No vendor firmware is included: on first boot `nura-firmware-loader` copies
LG's firmware from the phone's own partitions (modem, vendor, dsp, sns).

## IMPORTANT: safety fix, update if you run an earlier release

**Releases up to v2026.11.29.1 programmed the battery charger on the wrong
scale.** A 4.20 V charging voltage setting meant about 4.56 V, the setting used
until the tweaks load asked for the charger's maximum (about 4.8 V) on a 4.40 V
battery, and the charging and USB input current limits were twice the intended
values. Kernel r18 fixes this (checked by reading the charger registers on a
G8x). Update soon. Until then, do not leave the phone charging unattended. If
the screen or back cover lifts, or the phone swells or gets unusually hot,
unplug it and stop using it.

## New in this release (kernel r19, tweaks r50)

- **Modem crash just after waking fixed.** It took Wi-Fi and mobile data down
  and could freeze or reset the phone. 340 sleep cycles without one, where
  most test runs used to crash within 10. In 100 of 100 wake-ups Wi-Fi reconnected,
  typically in 3.3 s.
- **Faster recovery** if the modem still crashes: Wi-Fi is restarted as soon as
  the modem is back (8 and 12 s in two test crashes).
- **Mobile data driver:** fixes an endless interrupt loop, which probably also
  caused restarts that froze, and data going dead until a restart.

## From the previous release (kernel r18, tweaks r49)

- **Charger safety fix** (above).
- **Assistant as power key:** no press delay by default (a saved setting is kept;
  set LG G8x Tweaks > Buttons > Assistant press delay to 0).
- **Charge limit:** a battery already above the limit is now discharged to it.
- **Charging screen while off** (new, experimental): plugging a charger into a
  phone that is off shows the battery without starting the desktop, with your
  charge limit applied. Hold a side key to start the phone. Unplugging powers
  off; plugging back in within 5 seconds starts the phone. Any failure restarts
  into a normal boot. LG G8x Tweaks > Battery can switch it off. Tested with a real
  power-off with the cable in; keys tested with simulated presses.
  **Not yet tested: plugging into a phone that was off without a cable, and
  unplugging.**
- **Charging notification** with "Charge to 100 % once" and a button back to the
  limit (functions tested from the command line; buttons not yet by hand).
- **Hardware test** in LG G8x Tweaks > Diagnostics; saves a report to Documents
  with addresses, network names and device IDs removed.
- **Wi-Fi calling** (experimental, off by default, set up for 1&1 Germany only;
  not for emergency calls). Calls from the Calls app are not yet confirmed.
- **Calls starts at login** (before, it did not, so incoming calls might not ring).
- **Location:** GPS satellite assistance data loads (daily); a ModemManager bug
  that blocked it is fixed. With Location Services on, assisted GPS uses the
  modem's SUPL server (supl.google.com). A satellite fix is not tested.
- **Updates:** ModemManager, libqmi and q6voiced are now private copies inside
  the tweaks package, so the system packages are no longer pinned. `nura-update`
  fixes: the battery check, and packages installed from files update again.

Known issues: cameras can stop delivering pictures after sleep
(intermittent). If the modem crashes, storage can hang or a CPU can lock up
afterwards. 4G calls (VoLTE) do not work. A system upgrade
that rebuilds the boot image (kernel or initramfs) is written to the boot
partition without a boot test or automatic rollback.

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
