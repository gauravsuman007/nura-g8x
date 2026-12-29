# Lessons learned: LG G8x (mh2lm, SM8150) on mainline Linux

A reference for this project and for porting other Qualcomm phones. Each entry
says what went wrong, why, and what fixed it.

## 1. Boot chain

**LG ABL wants boot header v1 with the DTB appended to the kernel.**
The image is `Image.gz` followed directly by the DTB, packed into a v1 Android
boot image. `build-dtb.py` repacks `out/boot-nura.img` with a new kernel, DTB
and command line, and recomputes the SHA1 id in the header.

**ABL applies the slot's `dtbo` overlay on top of our DTB.**
The LG overlay refers to labels that mainline does not have, and a failed
overlay stops the boot. Fix: `build-dtb.py` adds every label the overlay needs
(`out/probes/ren.sym`, about 1600 of them) to `__symbols__` and points them at
one disabled node, `/dtbo-holder/dtbo-sink`. The overlay then applies harmlessly.
Lesson: on LG (and many vendor ABLs), check what the bootloader merges into
your DTB before blaming the kernel.

**Slot a has a blank `dtbo`.** Slot a holds LG's stock kernel and an
all-zero `dtbo_a`, so Nura cannot boot from slot a. Nura lives in slot b.

**`fastboot boot` (RAM boot) is the safe way to test.** Only `boot_b` holds
a verified image; test images never get flashed.

## 2. A/B slots, retries, and how the phone got stuck (2026-11-07)

What happened:
- Qualcomm ABL gives each slot a retry count (7). Every boot that is not
  marked *successful* uses one, including `fastboot boot` RAM boots.
- Nura never marked boots successful. A night of crash tests used up slot b,
  the ABL switched to slot a, slot a (blank dtbo) failed too, and both slots
  ended up unbootable. Then the ABL refused everything, including RAM boots
  (`Failed to load/authenticate boot image: Load Error`).
- LG's fastboot has no `set_active`. EDL needs the power button (broken) or
  a running system; LGUP needs Windows. No `fastboot oem` EDL command exists.

How it was solved without buttons or Windows:
1. Read Qualcomm's open-source ABL (`QcomModulePkg/.../FastbootCmds.c`):
   `HandleRawImgFlash` calls `FastbootUpdateAttr()` after writing any
   partition whose name starts with `boot`. That clears *unbootable* and
   resets the retry count of that slot. `CmdErase` does the same.
2. Flashed `boot_a` with its own backup (same bytes, checksum verified).
   Slot a got 7 retries back. The image must be sent raw, not sparse:
   it was smaller than `max-download-size`, so fastboot sent it whole.
3. RAM-booted Nura (the ABL accepted it again), then from Linux did what the
   ABL's `SetActiveSlot` does, using `sfdisk` on every `_a`/`_b` pair:
   - swap the partition type GUIDs (the inactive slot gets
     `77036CD4-03D5-42BB-8ED1-37E5A88BAA34`, the active one the real type),
   - set attribute bit 50 (active) on `_b`, clear it on `_a`,
   - `boot_b` attributes: bits 48-49 priority 3, 50 active, 51-53 retry 7,
     54 successful (bit 55 = unbootable, left clear).
   Script: `out/backup/gpt/switch-to-b.sh`. Tables before and after are in
   `out/backup/gpt/` and `out/backup/gpt/after/`.
4. The bootloader then reported slot b current, successful, 7 retries.

Never again (in place since 2026-11-07):
- `nura-boot-ok.service` (`devtools/bootok/`) marks the active slot
  successful after every boot: it finds the `boot_X` with bit 50, adds bit 54
  and clears bit 55 with `sfdisk --part-attrs`. A successful slot is not
  counted down. (Only the "already successful" path has run so far.)
  Superseded by `qbootctl.service`; nura-boot-ok must stay disabled (the
  `boot_slot_successful` test checks both).
- `ramtest.sh` reads `fastboot getvar all` before a RAM boot and stops
  (rebooting normally) unless slot b is current, bootable, and either
  successful or has at least 3 retries left.
- Keep `out/backup/gpt/` current: it is the known-good partition table.
- Recovery recipe if both slots are unbootable again: steps 1 to 3 above.

## 3. Test safety net

- **Auto-restart for test images** (`devtools/testwd/`): `nura-testwd.service`
  starts early (sysinit) only when the kernel command line has `nura.testwd`,
  which only test images get. It reboots when boot is not finished in 120 s,
  when no SSH session arrives within 120 s, or when SSH stays gone for 120 s.
  Test images also get `panic=10 softlockup_panic=1`.
  Keep an SSH session open (`g8x 'exec sleep 86400'`) during tests, or it
  will reboot the phone between commands.
- **Hardware watchdog**: `/etc/systemd/system.conf.d/50-watchdog.conf` sets
  `RuntimeWatchdogSec=30s` and `RebootWatchdogSec=30s`. systemd's default
  10 min reboot timeout is rejected by `qcom_wdt` ("Invalid argument").
  This rescued a reboot that hung in the kernel.
- The service cannot catch hangs before the root filesystem mounts, or hangs
  during shutdown; the hardware watchdog covers the shutdown case.
- **Never install an untested kernel module onto the root filesystem.**
  The patched `fastrpc.ko` crashed every boot, normal ones included. Load test
  modules from `/tmp` with `insmod` on a boot that has
  `modprobe.blacklist=<module>` (not `module_blacklist=`, which also blocks
  `insmod`).
- Time-box every wait by wall clock (`$SECONDS`), not by loop count: each
  `nc -G1` probe takes extra time, so "120 tries" ran far longer than 2 min.

## 4. Build workflow

- Build in one long-lived container (`nura-kbd`, image `nura-kbimg`, volume
  `nura-build`). A second container or toolchain changes
  `CONFIG_PAHOLE_VERSION` and forces a full rebuild (about 7000 files).
- `out/probes/kbuild.sh` applies `pmaports/kernel-src/apply.py` and every
  `extra-*.py`, builds `Image.gz` and modules, and shows a live count of
  recompiled files. Run it in a terminal tab so progress is visible.
  It prints `KDONE` or `KFAIL`. Patch scripts must not need arguments: a crash
  in one used to end the build silently.
- `build-dtb.py` must run after the kernel build (it uses `out/dbg/Image.gz`).
  Delete `pmaports/sm8150-lg-mh2lm.base.dtb` afterwards. Booting before
  rebuilding tested a stale image twice.
- Kernel modules live on the phone's rootfs: a kernel change in a module
  (like `fastrpc`) does nothing until the module is copied over.
- Watch Mac disk space during builds and delete own leftovers.

## 5. Phone access

- `out/probes/g8x` runs a command over SSH (with fallback);
  `out/probes/rs 'script'` runs it as root. `rs` does not forward stdin:
  embed files as base64 in the command instead of piping them.
- The Mac sometimes does not create the USB network interface after a boot
  even though the phone enumerates ("LG G8X ThinQ"). A cable replug fixed it;
  now the phone does it in software. `nura-usb-replug.service`
  (`devtools/usbreplug/`) watches `usb0` rx packets; after 40 s with no
  traffic from the host it writes "" then `a600000.usb` to
  `/sys/kernel/config/usb_gadget/g1/UDC`. A manual unbind/rebind brought the
  Mac link back in 10 s. The automatic trigger has not yet met a real failure.
- Detach test jobs with `systemd-run`: a background `&` job started through
  `rs` dies when the SSH command ends.
- Package signatures stay on: an apk signed by an unknown key (bootmac) was
  not installed.

## 6. Components

| Component | State | Key fix |
|---|---|---|
| Boot, SSH, UFS, CPU scaling, battery/charging | works | |
| Wi-Fi | scans | connection not tested (no credentials) |
| Bluetooth | works | no BD address: `local-bd-address = [67 FE 43 67 2A 02]` in DTS |
| GPU | initialises | GNOME triggers `gpu fault ... source=CCU` |
| Modem | up | no SIM fitted |
| Touch (Synaptics S3618, TouchComm) | works | own driver + GPI DMA fixes, see below |
| Display | simpledrm only | real DSI panel driver written, not enabled |
| Sensors (SLPI) | not working | see below |
| Audio, GPS, camera | not done | |
| Fingerprint | lock-screen unlock works (RAM test kernel #86; packaging open) | see "Fingerprint end to end" |

**Touch.** `pmaports/kernel-src/synaptics_tcm_s3618.c` on i2c17 address 0x20,
IRQ gpio122 (active low, needs pull-up), reset gpio54. TouchComm framing:
marker `a5`, code, 16-bit length, continued reads `a5 03`, padding `5a`.
Problems were all in the I2C GPI DMA path (FIFO mode is disabled on this SoC):
- Upstream GPI sent a lone read as a write (`multi_msg` false). Fixed in
  `apply.py`.
- A stale TX descriptor made every second read time out. Fixed in
  `extra-gpi.py` (skip set_config on a leading read once configured;
  `dmaengine_terminate_sync(tx_c)` after each read).
- The chip needs a write before lone reads: the driver sends identify
  `[02 00 00]` after reset.
Verified: 74 interrupts and about 580 input events from swipes.

**Sensors (SLPI, apds9169 proximity/light; working 2026-11-08).** Chain:
SLPI firmware -> fastrpc (kernel) -> `hexagonrpcd -s` (serves files to the
DSP) -> QMI "ssc" service -> libssc -> iio-sensor-proxy -> GNOME. Every link
needed a fix:
- Kernel: SLPI's `sensor_process` faulted at IOVA `0x1fffff000` until the
  sensors PD got a remote heap (upstream v2 patch "misc: fastrpc: Allocate
  message buffer from remote heap for sensors PD", in `extra-fastrpc.py`).
  That module first crashed the phone on load: the SCM hand-off gave HLOS
  RWX, which the hypervisor rejects; HLOS must keep RW. Also the DTS fastrpc
  node needs `memory-region` plus `qcom,vmids` HLOS/SSC_Q6/ADSP_Q6.
- hexagonrpcd 0.4.0 fails; built 0.5.0 with two patches
  (`pmaports/upstream-patches/hexagonrpc-*.patch`): closing a descriptor aliased to
  the root freed the root (crash), and LG keeps the registry under
  `mnt/vendor`. The DSP also reads `socinfo/*` files (soc_id 339,
  hw_platform MTP, ...) from the `-R` root; without them it stalls.
- Files: `/usr/share/qcom/sm8150/LG/mh2lm/{dsp,sensors/registry,
  sensors/sns_reg.conf,socinfo,acdb}`. Remove `sensors/config` (it makes the
  DSP rebuild the registry). macOS `tar` adds `._*` AppleDouble files; the
  DSP chokes on them (use `COPYFILE_DISABLE=1` and delete `._*`).
- iio-sensor-proxy starts before the DSP has served the registry, finds no
  sensors and exits: drop-in with `After/Wants=hexagonrpcd-sdsp`,
  `Restart=always`.
- Proximity stayed "far": LG's apds9169 driver reports covered as event
  type 3, while libssc only knows 0 (far) and 1 (near) and asserts
  otherwise. `pmaports/upstream-patches/libssc-0001-proximity-nonzero-is-near.patch` treats any
  non-zero type as near; the patched libssc 0.4.4 is in `/usr/local/lib`
  and the iio-sensor-proxy drop-in sets `LD_LIBRARY_PATH`. Verified covered
  and uncovered.
- Light: the sensor reports on change only (`stream-type: on-change`); the
  report carries three floats `[lux, ?, 123]`. Lux stayed 0 in a test where
  light may not have reached it; auto-brightness not confirmed yet.
- Read sensors directly with `ssccli --sensor light|proximity -v` (root).
  Claiming sensors over D-Bus from an SSH login is refused (polkit wants
  the active session); use root.

**Display.** The panel is an OLED (R66456, DSI command mode, DCS 0x51 with
12-bit big-endian brightness). Under simpledrm, blanking only freezes the
picture, so a real screen-off needs the DSI driver
(`panel-lg-r66456.c`, `pmaports/dsi-fragment.dtsi`). Enabling it needs the
fragment in the DTS and `msm.separate_gpu_kms=1` removed from the command line.

**Speakers (working 2026-11-07).** Two CS35L41 amps on QUP SE4 I2C
(`&i2c4`, 0x40 left = bottom speaker, 0x41 right = earpiece), shared reset
gpio36, IRQs gpio26/125, fed by secondary MI2S (`SECONDARY_MI2S_RX`, data
line SD1 → `qcom,sd-lines = <1>`). Source: LG `sm8150-mh2lm_common-sound-
cs35l41.dtsi` and LineageOS `mixer_paths_tavil.xml` (speaker path:
`SEC_MI2S_RX Audio Mixer MultiMedia1`, right amp slot 1). Fragment:
`pmaports/audio-fragment.dtsi` (`AUDIO=1 build-dtb.py`). Four separate
problems had to be found, each giving silence:
1. `gpio-reserved-ranges` had `<126 4>` copied from reference boards; on LG
   these are the sec_mi2s pins. Unreserve and mux them (`sec_mi2s`).
2. The sm8150 card driver (`sound/soc/qcom/sm8150.c`) had no
   SECONDARY_MI2S case (`invalid dai id 0x12`). Patch: `extra-sm8150-sec-mi2s.py`.
3. The CS35L41 PLL runs from SCLK and must be told the rate
   (`snd_soc_component_set_sysclk(..., bclk)` + dai sysclk); without it the
   amp powers up but stays silent.
4. The back end is fixed up to 24-bit in 32-bit slots, so bclk = 3.072 MHz.
   Setting the q6afe IBIT clock in `startup` (before the format is known)
   locked it at 1.536 MHz and a later change fails with -22. Set it in
   `hw_params` from `params_rate * params_physical_width * 2`.
   Check: CS35L41 `IRQ1_STATUS3` (0x10018) bit 1 = PLL locked.
Without DSP firmware, `PCM Source = ASP` plays straight to the DAC.

**Microphone (regressed and fixed 2026-11-08, found by the test suite).**
Built-in mic = AMIC1 -> ADC1 -> DEC6 -> SLIM TX6 -> AIF1_CAP ->
SLIMBUS_0_TX -> MultiMedia2 (`hw:N,1`), same as LineageOS `amic1`. It
recorded room noise on the day it was set up, then returned exact zeros
although DAPM and the codec registers were right (MICB1 on, ADC1 on, DEC6
unmuted, TX6 = DEC6). Exact zeros mean no data reaches the DSP. Ruled out by
test: a boot race (reboot), the DSI display driver (RAM-booted image without
it), kernel modules (byte-identical). Cause: the UCM profile written after
the first mic test set `SLIM RX0/RX1 MUX = AIF1_PB` in the verb, so it was
always on. With the headphone RX ports routed while no RX stream runs,
SLIMbus capture delivers zeros. Fix: route RX0/RX1 only in the Headphones
device's enable sequence and set them back to ZERO on disable. Still open:
mic and headphones at the same time (headset calls) need checking.
Do not unbind/bind the sound card to "reset" it: afterwards the DSP rejects
SLIMBUS_0_TX (`AFE enable for port 0x4001 failed -22`) until reboot.
`AIF1/2/3_CAP Mixer SLIM TX6` all read "on" because `slim_tx_mixer_get`
reports a per-port value, not per-AIF; this is cosmetic.
Lesson: check old features again after every config change; the
regression came from a file written minutes after the feature was verified.

**Hardware test suite.** `tests/run.sh` runs `tests/phone/hwtest.py` as
root (44 checks, about 3 minutes), streams results, and compares numbers
with `tests/baseline.json`. Its first run found: a leftover failed debug
unit, the mic regression, GPU hangs, and its own wrong assumptions (panel
power mode is 0x1c, not 0x9c; MemTotal is 5.27 GiB; Cloudflare needs a
User-Agent; compass lives on `/net/hadess/SensorProxy/Compass`; the light
sensor sends nothing while the panel is off).

**GPU hangs (open, 2026-11-08).** gnome-shell's render jobs hit Adreno
640 read translation faults from the colour cache (`source=CCU`), about once
a minute at the clock redraw, and every few faults one becomes a hang that
the kernel recovers ("hangcheck recover"). Every hang shows an empty second
command buffer (`ib2 .../0000`). It happens in several processes (the GDM
greeter, the user session, the headless remote session) and is not caused
by UBWC: `FD_MESA_DEBUG=noubwc` in all shells did not change it. The same
signature is reported for gnome-shell on the Xiaomi Redmi K20 Pro (SM8150,
mainline) and for Flutter on Adreno 640 (empty IB). So it is a Mesa or
msm-driver bug on A640, not specific to this port. Test settings go in
`/etc/environment.d/*.conf`, which a GDM restart applies to the greeter but
not to a user whose `systemd --user` survives (use
`systemctl --user set-environment` there).

*Update (2026-11-08, later).* The earlier noubwc test was wrong: the setting
stayed in the user session's environment and made things much worse. A
reliable reproducer is waking the screen with volume-down and blanking it
through `org.gnome.Mutter.DisplayConfig PowerSaveMode=3`
(`out/probes/gpuab.sh`, which A/B tests one environment setting). With
`FD_MESA_DEBUG=noubwc` there were 38 faults in 4 wakes; without it, 0 faults
in 4 wakes and one burst of 4 faults in 10 minutes with the screen on. noubwc
is now unset (it was never in a config file). In the stuck long-running
shell, the faults all hit the same address just inside a freed 10 MiB
(screen-sized) buffer, so the remaining bug looks like the GPU still reading
a scanout buffer after Mutter released it. Next step: capture a hang with
`/sys/kernel/debug/dri/1/hangrd` or a devcoredump and decode it with Mesa's
`crashdec`. glmark2 alone never faults. Don't restart gdm for tests: it locks
the login keyring and breaks remote desktop until the user logs in.

**Display (working 2026-11-07 with `DSI=1`).** Black screen cause: the R66456
DDIC ignores every DSI command for a while after reset. The driver sent LG's
on-sequence 10 ms after reset; all writes "succeeded" but the panel stayed in
sleep (DCS 0x0A power mode 0x08). Waiting 120 ms after reset fixes it (power
mode 0x1c right after init). Diagnose with `mipi_dsi_dcs_get_power_mode()`:
reads work even when writes are ignored. Also: brightness writes made before
the panel is ready are dropped, so re-send the level at the end of prepare;
vpnl (L17A) is pinned to LG's 3.0 V. Earlier steps, below, kept for reference.

With `DSI=1` the msm/DPU driver binds, GNOME renders and blank/unblank work,
but (before the fix above) the panel stayed black. Boot crashed first: the bootloader splash keeps scanning out while the
display IOMMU attaches, faults trigger a snapshot before CRTC state exists,
and copying it oopses (fixed in `extra-msm-snapshot.py`). Remaining clue:
`dsi_err_worker: status=c` (lane 0 PHY error + FIFO) and
`disp_cc_mdss_pclk0_clk_src: rcg didn't update`. LG panel: no DSC, 4 lanes,
command mode with TE pin, 1056.6 MHz bit clock.

**Screen timeout and wake (tested by injection).** GNOME `idle-delay` 300;
`90_nura-g8x.gschema.override` disables auto-suspend (the power button cannot
wake it). `nura-touch-guard` inhibits the touchscreen while the DSI connector
dpms is Off (pocket guard). Writing key events to the real button node
(`/dev/input/event1`, pm8941_resin) wakes GNOME; a uinput virtual keyboard
did not. With the screen dark and the proximity sensor covered, the guard
also inhibits both volume-key input devices (verified 2026-11-08). A claim on
iio-sensor-proxy is lost silently when that service restarts, and the guard
first kept its stale flag and stayed blind; it now re-claims every 5 s while
dark.

**GPS.** ModemManager exposes the modem GNSS (`--location-enable-gps-nmea`);
NMEA arrives, geoclue `modem-gps` is enabled. No fix indoors yet.

**USB link.** The NCM gadget gets a random host MAC each boot; macOS then
sometimes never names/activates the interface, and no software replug helps.
`nura-usb-mac.service` pins host/dev MACs early in boot.

**Wi-Fi (working on 2.4 and 5 GHz, 2026-11-07).** WCN3990 (ath10k_snoc).
5 GHz cause: the firmware reports 160 MHz VHT support, the home AP offers
160 MHz, so mac80211 started the station vdev as `11ac-vht160` and no Auth
frame was ever acknowledged ("send auth ... timed out", 3 tries in 60 ms).
Found with `echo 0x1000c90 > /sys/module/ath10k_core/parameters/debug_mask`
(`mac chanctx add freq 5200 width 5`, `phymode 11ac-vht160`). Fix: clear the
160 MHz VHT capability bits for WCN3990 in `ath10k_create_vht_cap()`
(`extra-ath10k-wcn3990.py`); result 866.7 Mbit/s VHT80 2x2. The same script
carries the ath-next WCN3990 station fixes (PMF peer flag; VDEV_DOWN after a
failed attempt, which otherwise holds the next Auth frames ~20 s).
Ruled out on the way: password, regulatory, firmware (LG wlanmdsp is the same
WLAN.HL.3.0.c4-00180), board file (board_id 0xff → default `bdwlan.bin`),
supplies. **Do not force the modem radio on without a SIM**: `mmcli
--set-power-state-on` crashed the modem firmware and with it Wi-Fi and the UI.
`rmmod ath10k_snoc` hangs on a second unload. Stopping ModemManager also stops
NetworkManager. Large files to the phone: use scp, not `rs` arguments.

**Fingerprint (researched 2026-11-08, judged not feasible; superseded: it works since 2026-11-17, see "Fingerprint end to end" below).** The G8x has an
Egistec ET713 optical sensor under the OLED. On Android it is driven by a
trusted app in Qualcomm's TrustZone (QSEE) through LG's fingerprint HAL; the
kernel never sees fingerprint images. Mainline has no general way to load
and talk to QSEE trusted apps on SM8150 (`qcom_qseecom` only allows the UEFI
variables app on listed laptops), and no libfprint driver exists for any
in-display phone sensor that runs through a TEE. The sensor also needs the
panel's high-brightness mode and a touch-down signal under the icon.
The desktop side would work: GNOME Shell's lock screen supports fingerprint
unlock through fprintd and PAM (`gdm-fingerprint`), and Phosh's lock screen
did not have it as of 2022. Projects that got an under-display sensor
running did it through the vendor HAL on vendor TEE (CMF Phone 1, Goodix on
Trustonic) or a custom bridge (Pixel 7 Pro in Omarchy Mobile). For this phone
that means libhybris plus the LG HAL plus a QSEECOM kernel driver that
mainline does not have, so it is out of reach.

**Boot slot marking.** postmarketOS ships `qbootctl` (`qbootctl -m` marks
the current slot successful, `qbootctl-systemd` runs it every boot). It
reads the slot from GPT attributes when `slot_suffix` is missing from the
command line, and gave the same result as the hand-written `devtools/bootok`
(GPT unchanged when the slot was already marked). `nura-boot-ok` is now
disabled on the phone.

**Light sensor and auto-brightness (working 2026-11-08).** The first float
of the apds9169 report is lux (`[lux, raw, 0]`, e.g. 25 lux indoors, about
1000 under a lamp). The earlier zero readings were a dark room at night. The
sensor sends nothing while the panel is off. GNOME's auto-brightness
(`ambient-enabled`) follows it: 305 -> 1358 (of 4095) as light went from 24
to 1000 lux.

**Hardware video (researched 2026-11-08).** SM8150 has an Iris1
(legacy VPU5) codec. Mainline has no `sm8150` entry in either the venus or
the iris driver, though `VPU_VERSION_IRIS1` exists unused in venus.
Firmware (`venus.mdt`) and the video clock driver (`videocc-sm8150`) are
present. Out-of-tree ports exist: `CFM880/nabu-iris` (Iris driver, Xiaomi
Pad 5, postmarketOS `qualcomm-sm8150` 6.14 tree, DT node and OPP table
`200/240/338/365/444/533 MHz`, SMMU stream 0x2300 on v2 silicon) and
`snowf14k3/venus-vaapi-driver` (Venus on Redmi K20 Pro, H.264 decode and
encode). A port is a multi-day kernel job.

**Remote desktop (RDP, 2026-11-08).** `gnome-remote-desktop` (already in the
image) shares the running GNOME session: `grdctl rdp set-tls-key/-cert`
(self-signed cert in `~/.local/share/gnome-remote-desktop/`),
`set-credentials`, `disable-view-only`, `enable`, then
`systemctl --user enable --now gnome-remote-desktop`. Port 3389 answers over
USB (172.16.42.1) and Wi-Fi. Credentials: `out/probes/.rdp`.
- Login works, but GNOME refuses to share a **locked** session ("Session
  creation inhibited"); the shell inhibits remote access while the lock
  screen is up. So sharing works only while the phone is unlocked, unless
  auto-lock is turned off (`org.gnome.desktop.screensaver lock-enabled`).
  Turned off on 2026-11-08 at the user's request (user dconf setting);
  re-enable with `gsettings set org.gnome.desktop.screensaver lock-enabled true`.
- System mode (`grdctl --system`, remote login through GDM) would avoid that,
  but GNOME Mobile's shell crashes when started headless
  (`this.primaryMonitor is null` in `init.js`, SEGV), so it is disabled.
- Tried and removed (2026-11-08, user wants no custom remote-desktop code):
  a headless GNOME session for a second user with a `--virtual-monitor`
  drop-in. The mobile shell drew only the wallpaper there (portrait and
  landscape) and blanked when idle. Everything is back to stock: the
  Settings switch drives user-mode gnome-remote-desktop on port 3389.
- grd keeps the RDP credentials in the **login keyring** (no TPM). After a
  gdm restart the session can come up with the keyring locked, and grd then
  refuses every client ("Credentials are not set", client sees
  ERRINFO_LOGOFF_BY_USER). Unlocking the keyring (logging in with the
  password) fixes it; nothing to change in grd.
- Verified from the Mac on 2026-11-08 with `out/probes/rdptest.sh 3390` (now port 3389):
  phone UI visible, swipe, tap, Super and typing all reach the phone.
  Docker cannot reach the phone, so `out/probes/tcprelay.py` relays from
  the Mac's loopback; the phone's sshd forbids port forwarding. Do not name
  a zsh variable `HOST` (zsh presets it to the Mac's hostname). A bare TCP
  probe (`nc -z`) leaves gnome-remote-desktop refusing sessions for a while,
  so probe after the session, not before.
- Testing from the Mac: Docker containers cannot reach the USB or Wi-Fi
  addresses, so the FreeRDP test ran on the phone against 127.0.0.1 under
  Xvfb. FreeRDP's `/from-stdin` also prompts for a domain; use
  `/args-from:<file>` with `/d:`.

## 7. Working style that helped

- RAM-boot first, flash only verified images, back up every partition
  before touching anything (`out/backup`, checksums in `mac.sums`).
- Read the bootloader's source when the bootloader is in the way.
- When the phone stops answering, check in this order: `fastboot devices`,
  USB product name (`ioreg`), network interface, SSH.

**Flashlight (working 2026-11-08, RAM-booted kernel).** The rear flash is two
LEDs on PM8150L flash channels 1 and 2 (LG `qcom,leds@d300`, torch 100 mA and
flash 800 mA per channel). Mainline `leds-qcom-flash` drives it with one
ganged `led-0` node (`led-sources = <1>, <2>`; the current limits in the node
are totals, split across the channels). Shows up as
`/sys/class/leds/white:flash`. GNOME has no torch switch; use
`brightnessctl -d white:flash set 1`.

**Vibration (working 2026-11-08, RAM-booted kernel).** The motor is an LRA
driven by a Dongwoon DW7800 at 0x59 on QUP SE4 I2C (the speaker amp bus),
not the PM8150B haptics block. LG's driver (`drivers/tspdrv/dw7800` in their
kernel source) shows how it works: software reset (reg 5 = 1), timing
(reg 6 = 0x20: 10 ms timeout, 8 kHz), LDO (reg 7 = 8, 2.8 V), enable
(reg 8 = 0), then stream signed 8-bit samples into the FIFO (reg 4), keeping
the fill level (reg 3) under about 80. The chip goes to standby by itself
when the FIFO is empty. `pmaports/kernel-src/dw7800-haptics.c` is a new
force-feedback (rumble) driver that streams a 205 Hz sine scaled by
strength. feedbackd needs a udev rule naming the device
(`device-lg-mh2lm/haptics/70-feedbackd-dw7800.rules`). It must be numbered
below 73: systemd applies `uaccess` in `73-seat-late.rules`, and with the
rule at 90 feedbackd got "Permission denied". Tested by the FIFO filling
during playback. Nobody has felt it yet, so strength and resonance
frequency may need tuning (`dongwoon,resonance-hz` in the DT).

**Gyroscope (working 2026-11-08).** libssc 0.4.4 already supports it
(`ssccli --sensor gyroscope`; values are rad/s although ssccli prints "m/s"),
about 24 samples/s. The first sample after start is saturated (34.9 rad/s on
every axis) and the second still settling, so `nura-gyro` drops the first 5.
`unit/gyro/nura-gyro` (+ `.service`, root) exposes it as a uinput "Nura SLPI
gyroscope": ABS_RX/RY/RZ in mdeg/s, resolution 1000 per deg/s,
INPUT_PROP_ACCELEROMETER (the SDL/game-controller gyro convention; libinput
ignores it). Sensor (Android) axes. About 0.1% CPU. Test: `gyroscope`.

**GPU hangs fixed (2026-11-08, RAM-booted kernel).** Crash dumps (collected
from `/sys/class/devcoredump`) showed the faulting address is in none of the
buffers the submit lists. It sits in a gap where a freed buffer used to be,
and in a long-running shell it repeats once a minute at the clock redraw. So
Mesa (freedreno) still issues a colour-cache read of a freed render target.
That Mesa bug is still open. The hang itself comes from the kernel: msm turns
on SMMU "stall on fault" so it can capture a crash dump, and a stalled GPU
read then needs hang recovery. msm only re-enables the stall once the
previous dump has been collected, so faults usually didn't hang. With a
collector reading the dumps, every fault hung (20 faults, 20 hangs in
20 minutes). `pmaports/kernel-src/extra-msm-nostall.py` adds
`msm.stall_on_fault` (off by default here): 20 faults and 0 hangs in
20 minutes, and nothing visibly wrong. Set it to 1 to capture dumps again.
`msm.enable_eviction=N` made no difference. Tools: `out/probes/gpusoak.sh`
(wake/blank soak), `out/probes/gpuab.sh` (environment A/B, but it restarts
gdm). Building Mesa's `crashdec` to decode the command stream is the next
step for the Mesa bug.

**Microphone boot race (open, 2026-11-08).** The built-in mic returns
digital silence (all zeros) on roughly 40% of boots. That happens on the
flashed kernel too (2 of 5 boots), so the earlier "mic fixed" verdict was
based on lucky boots. A failing boot stays silent until a reboot. What was
checked, comparing good and bad boots:
- Codec registers (WCD9340 regmap, 29k lines): identical.
- DAPM path: AMIC1 → ADC1 → DEC6 → SLIM TX6 → AIF1_CAP is fully powered on both.
- The DSP back end SLIMBUS_0_TX starts on both.
- `slim_stream_prepare`/`enable` return 0 with the same channel (TX port 6)
  and the same logical addresses (207/206) on both.
- On bad boots, the codec's SLIMbus port interrupt status registers
  (0x096…) stay 0, so the DSP never pulls samples from the port.
- Not the cause: the flash LED node (fails without it), runtime PM of the
  NGD controller (kept it on and still failed 3 of 5), and the "QMI wait
  timeout" message. That message is harmless: the NGD "up" worker is queued
  twice, by subsystem restart and by the domain notification, and the second
  run times out after the first has already enabled the controller.
- Restarting the ADSP remoteproc to recover wedged the phone (load 14);
  don't.
So the remaining fault is inside the ADSP's SLIMbus master or AFE. Next idea:
compare the AFE port start messages (q6afe tracing) on good and bad boots.

**Microphone boot race fixed (2026-11-09).** The conclusion above was wrong:
the fault was in the codec, and the identical "register dumps" were the
regmap *cache*. A 5-boot survey (`out/probes/micsurvey.sh`: 2 s capture plus
the boot order of the audio drivers) split cleanly: on all silent boots the
codec component (`WCD934X Minor:0x1 Version:0x401`) registered *before* its
SoundWire master child probed (`din-ports (2) mismatch`); on good boots the
SoundWire master came first. Disabling the (unused) SoundWire master made it
4 of 4 silent, which gave the mechanism: the SoundWire master enables the
codec's MCLK/sysclk and it then stays on (the disable path skips while the
SWR clock is set). The WCD934x digital core drops register writes while that
clock is off, so when `wcd934x_comp_init` ran first its writes never reached
the chip, while regmap cached them as done. Fix
(`kernel-src/extra-wcd934x-mclk.py`): enable MCLK before `comp_init` and keep
it on, as good boots did. Result: 8 of 8 boots record sound (before: about 3
of 5 silent). Lesson: with a cached regmap, a debugfs register dump shows
what the driver wrote, not what the chip holds; read with the cache bypassed
before calling registers "identical".

Found along the way and fixed (`extra-wcd934x-txmixer.py`): the codec's
"AIFn_CAP Mixer SLIM TXm" controls shared one value per port across all
three AIFs. Any AIF read "on", and an "on" written to AIF1 was ignored if
the boot-time alsactl restore had already put the port on AIF2 or AIF3. They
now report and move membership per AIF. The fixed module is installed in
`/lib/modules/7.0.0-sm8150/updates/` (no MODVERSIONS, so it also loads on
the flashed kernel). It did not cure the race by itself.

**GPU fault root cause (2026-11-08, decoded with Mesa crashdec).** Mesa's
`crashdec` was built from the 26.2.6 source in the `nura-pmb` container
(`meson -Dtools=freedreno`, `ninja -j1`; more jobs get OOM-killed). The decoded
dump shows a GMEM (binned) render pass in gnome-shell into a small offscreen
target: colour and depth both 4608-byte pitch, array pitch 0x7e000 (112 rows),
in 512 KiB buffers. The fault address is depth base + 0xb5000 (row 161), past
the end of the depth buffer. So the tile reload (restore) reads full tiles
without clipping to the buffer height. That is a Mesa freedreno a6xx bug.
Turning stall-on-fault off removed most hangs, but a terminated read still
hung the GPU about once per boot. Workaround: GNOME Shell renders without
GMEM (`FD_MESA_DEBUG=nogmem`) through a user-unit drop-in
(`unit/gpu/nura-gpu.conf` → `/etc/systemd/user/org.gnome.Shell@.service.d/`),
applied at next login. `noubwc` made it worse (it changes buffer sizes).
Upstream report material: decoded dump in `out/gpucrash/`.

**Screen rotation (fixed 2026-11-08).** The SLPI accelerometer gives Android
axes (upright y = +g); iio-sensor-proxy wants upright y < 0 and left-edge-up
x > 0, so rotation went the wrong way. udev rule
`device-lg-mh2lm/sensors/81-lg-mh2lm-accel-mount.rules` sets
`ACCEL_MOUNT_MATRIX=-1,0,0;0,-1,0;0,0,-1` on `/dev/fastrpc-sdsp` (the device
iio-sensor-proxy's ssc drivers read it from). Needs checking by hand.

**Camera bring-up (in progress, 2026-11-08).** Build with `CAMERA=1 python3
build-dtb.py` (adds `pmaports/camera-fragment.dtsi`; off by default).
- Stage 1 done: camera clock controller (`SM_CAMCC_8150=y`), two CCI
  controllers (0xac4a000 IRQ 460, 0xac4b000 IRQ 271, the sm8250 CCI
  compatible works), sensor rails from PM8150L GPIOs, MCLKs at 19.2 MHz
  (listed as CCI clocks so the CCI driver turns them on), resets released.
  Scan result:

  | Camera | CCI bus | Sensor | ID | Other parts |
  |---|---|---|---|---|
  | rear main 12 MP | CCI0 m0 (i2c-2) | 0x10 | reg 0x0016 = 0x0363: Sony IMX363 | 0x3e focus/OIS, 0x50 EEPROM |
  | rear wide | CCI0 m1 (i2c-3) | 0x10 | reg 0x0000 = 0x30d3: Samsung S5K3M3 family (S5K3M5 is 0x30d5) | 0x50 EEPROM |
  | front 32 MP | CCI1 m0 (i2c-4) | 0x2d | reg 0x0000 = 0x0841: Samsung S5KGD1 | 0x54 EEPROM |

  None has a mainline driver yet; `s5k3m5.c` is the closest base for the
  wide camera. The EEPROMs answer but need 16-bit addressing (i2ctransfer
  without SMBus).
- Stage 2 done: CAMSS probes with a new `qcom,sm8150-camss`
  compatible that reuses the SM6150 (Titan 17x) tables
  (`kernel-src/extra-camss-sm8150.py`; module installed in
  `/lib/modules/.../updates/`). Addresses, IRQs and the IFE SMMU stream IDs
  come from the stock DT; `soc_ahb` maps to `CAM_CC_SLOW_AHB_CLK_SRC`.

**Rear camera works (2026-11-09, RAM boot).** IMX363 → CSIPHY0 (4 lanes) →
CSID0 → VFE0 RDI0, 4032x3024 RAW10 at 30 fps; libcamera (simple pipeline +
GPU soft ISP, already in the image) lists it and captures through `cam`, so
GNOME Snapshot can use it via PipeWire. Four separate faults, each silent:
1. **No sensor driver.** `kernel-src/imx363.c` comes from sdm670-mainline
   (Pixel 3a); built as a module by `extra-imx363.py`. It needs a 24 MHz MCLK
   (`0x0136 = 0x18`), so MCLK0 is set to 24 MHz, and it drives its reset line
   as "1 = running", so the DT says `GPIO_ACTIVE_HIGH` for gpio28 (with
   active-low the chip stayed in reset: "Error reading reg 0x0016: -6"). It
   needs `v4l2-cci.ko` next to it in `updates/`.
2. **Wrong CSIPHY table.** SM8150's CSIPHY is v1.1 (stock DT
   `qcom,csiphy-v1.1`); the SM6150 entry uses the QCM2290 (v1.2.x) table, so
   the sensor streamed (frame counter 0x0005 ran) but the VFE never saw a
   start-of-frame. The downstream `cam_csiphy_1_1_hwreg.h` 2-phase table is
   in `kernel-src/csiphy-sm8150-table.h`. The endpoint also needs
   `clock-lanes = <7>`.
3. **Camera NoC clock never raised.** camss sets no rate for `camnoc_axi`,
   which stays at the 19.2 MHz boot rate. The VFE then gets start-of-frame
   and one reg-update but never a buffer-done, with no SMMU fault and no
   violation bit. The camss node now sets `CAM_CC_CAMNOC_AXI_CLK_SRC` to
   400 MHz and slow AHB to 80 MHz (stock nominal levels). The Titan 175 VFE
   and bus registers are identical to 170 (diffed against downstream
   `cam_vfe175.h`), so `vfe_ops_170` is right.
4. **libcamera soft ISP needs CMA.** Its output buffers come from the CMA
   dma-heap; 32 MB failed at 1080p ("dma-heap allocation failure"), so
   `CONFIG_CMA_SIZE_MBYTES=256`.
- Debug aid: `camss.vfedbg=1` logs raw VFE/bus IRQ status, `=2` also the
  write-master registers. Capture without libcamera: `out/probes/camtp.sh
  sensor|tp` (CSID test pattern with `tp`); `out/camtools/raw2png.py`
  converts RAW10 to PNG. Wireplumber holds the video nodes, so camss cannot
  be reloaded while it runs.
- Open: focus (actuator at 0x3e has no driver, so close objects are blurred);
  libcamera has no IMX363 sensor helper yet ("Failed to create camera sensor
  helper"), so its gain model is generic.
- Wide camera experiment (failed, removed): letting mainline `s5k3m5.c`
  accept the S5K3M3 id (0x30d3, `out/probes/extra-s5k3m3.py.disabled`) with
  MCLK1 at 24 MHz on CSIPHY1: the chip takes the 3M5 sequence and reports
  streaming (0x0100 = 0x0100), but no start-of-frame reaches the VFE, and
  libcamera's `cam` then hangs. Needs the real 3M3 mode tables. The front
  S5KGD1 is a 32 MP quad-Bayer sensor with no driver at all.
- LG's register tables are in `com.qti.sensormodule.<sensor>.bin` (vendor
  `lib64/camera`, extracted to `out/camblobs/`), a Chromatix "Parameter
  Parser V1.3.1" tree: a name table (node id → field name such as
  `regSetting`, `slaveAddr`, `registerData`, `delayUs`), then the nodes as
  64-bit words (`id, value...`). Register addresses are inline (0x0136,
  0x0137, ... for IMX363) but each data field holds a count of 1, so the data
  values sit in a separate pool (decoded 2026-11-09, below).

**Chromatix module format decoded, front camera works (2026-11-09).**
- Layout (`out/camtools/chromatix.py`): from file offset 0xe8, 0x48-byte
  name records `{u64 id, char name[0x28], u64 0xffffffff, u64 offset, u64
  size}`; offsets are relative to the data pool whose start is the u64 at
  file offset 0xc0 (0x1d0740 for s5kgd1). A `regSetting` array is 0x50-byte
  records: `{0, slaveAddrID, regAddr, dataCount, dataID, addrType,
  dataType, 0, delayExists, delayID}`; the values live at the pool offset of
  the `registerData` node with that ID (one u32 per 8 bytes). Types 1/2/4 =
  byte/word/dword. Order in a module: N resolution modes, stream on, stream
  off, group hold on/off, masterSettings, slaveSettings, initSettings, test
  patterns; `resolutionData` (256 bytes per mode) holds line length, frame
  length, output pixel clock, lane count and fps (double).
- `out/camtools/gen_s5kgd1.py <bin> <out.h> <prefix> <init id> <mode id>`
  turns a module into a driver register header.
- **Front S5KGD1** (`kernel-src/s5kgd1.c`, new driver): CCI1 m0 0x2d, CSIPHY2,
  MCLK2 19.2 MHz (`0x0136 = 0x1333`), reset gpio9 active-low, rails PM8150L
  gpio10/11/12. 5474-write init (firmware patch through the 0x6028/0x602a/
  0x6f12 indirect window, about 0.5 s at 400 kHz) plus LG mode 1:
  3264x2448 2x2-binned at 30 fps, 4 lanes, 761.6 Mbps per lane (link
  frequency 380.8 MHz). Streams at 30 fps through libcamera first try; GRBG
  colours are right in daylight (a dark room just looks green). Module
  parameter `bayer=0..3` overrides the CFA order. `rmmod s5kgd1` warns in
  `clk_branch_toggle` (MCLK2 is also a CCI1 clock); harmless.
- **Autofocus**: the rear lens motor is driven by the LC898123F40 OIS/AF chip
  at CCI0 0x3e (LG CamX actuator `lc898123f40act`, `registerParam`: lens
  position = 32-bit value at 0xF01A; OIS module data enables the servo with
  0xF012 = 1). The chip runs its factory firmware, so no download is needed.
  Boot value is 1026; a 0..2047 sweep visibly moves focus (`out/probes/
  camaf.sh`). `kernel-src/lc898123.c` exposes it as a V4L2 lens subdev
  (`focus_absolute` 0..2047) linked by `lens-focus` from the imx363 node.
  libcamera's simple pipeline has no AF algorithm, so focus is manual for now.
  LG's GPL kernel only has the generic cam_actuator; the useful data was in
  the CamX module.
- **Wide S5K3M3** (`kernel-src/s5k3m3.c`, same driver shape, tables from
  `com.qti.sensormodule.s5k3m3.bin`): CCI0 m1 0x10, CSIPHY1, MCLK1 19.2 MHz
  (the earlier s5k3m5 attempt used 24 MHz and the 3M5 PLL, hence no SOF),
  reset gpio30 active-low. 17-write init (soft reset 0x6010 then 3 ms) and
  LG mode 0: 4160x3120 at 30 fps, 4 lanes, 1190.4 Mbps per lane (link 595.2
  MHz: OP PLL 19.2/3*93). Streams at 30 fps with correct colours (GRBG). The
  gpio9/gpio30 reset hog is gone; the drivers own the resets.
- **Orientation and names (2026-11-09):** with the stock "roll" values as
  DT `rotation` (rear 90, front 270) Snapshot showed wide and front upside
  down, and IMX363 (no rotation set) turned 90 degrees. libcamera counts
  the other way from LG's roll, so the DT now says rear 270 (main and wide)
  and front 90, plus `orientation` for all three (pending a check in
  Snapshot). Names come from PipeWire `node.description`;
  `unit/camera/51-nura-cameras.conf` (in /etc/wireplumber/wireplumber.conf.d/)
  sets Main, Wide and Front, with Main as default. The drivers now report the
  real analogue crop (front 24,16 6528x4896 of 6560x4928; wide 32,8
  4160x3120 of 4224x3136); all modes are 4:3.
- **Restart in the camera app was the test watchdog**, not a crash:
  `nura-testwd` reboots a RAM-booted test image after 120 s without ssh.
  Keep `g8x 'exec sleep 3000'` running during RAM tests that the user drives.
- **Exposure start (2026-11-09):** the soft-ISP AGC (libipa
  AgcMeanLuminance: instant for 10 frames, then a 0.2 filter) starts from
  the sensor's current controls, so the drivers now start at full-frame
  exposure (imx363 also 256 gain, Samsung 4x). First-frame brightness went
  from 63/3/38 to 64/61/108 (main/wide/front). Without libcamera sensor
  helpers the gain model is generic, so IMX363 overshoots (creeps to 227)
  and convergence stays slow; `pmaports/libcamera-nura-sensors.patch` adds
  helpers (IMX363 Sony 512 code, S5K code/32, black level 4096) and sensor
  properties (delays 2/2/2). Built on the phone (meson: -Dpipelines=simple
  -Dipas=softisp -Dsoftisp-gpu=enabled, source in ~/lcbuild) and installed
  over the package; the package files are saved in
  /var/backups/libcamera-pkg/ (an apk upgrade of libcamera undoes it; reinstall
  the tuning yamls afterwards, `ninja install` overwrites imx363.yaml).
  Result: main settles in about 8 frames at 120-130 (was creeping to 227),
  wide in about 8 frames. Two helpers cannot share one class: the
  REGISTER macro names a static after the class.
- **LG colour matrices:** in `com.qti.tuned.<sensor>.bin` the cc13 table is
  float32 records every 0x48 bytes: 3x3 matrix, 3 offsets, then the CCT
  range (start, end); four ranges (to 2450 K, ~3000 K, ~4000 K, 4600 K+).
  `out/camtools/findccm.py` finds them, `gen_tuning.py` writes
  `unit/camera/tuning/<sensor>.yaml` (installed in
  /usr/share/libcamera/ipa/softisp/; this replaced the packaged
  imx363.yaml made for the Pixel 3a module).
- Research summary: `research_notes/camera-quality-linux.md`.
- Testing note: the phone suspends after the screen timeout and long
  captures stall; run test scripts under `systemd-inhibit --what=sleep:idle`
  (as root). The torch is not needed in daylight; switch it off after use.

*Verified:* with `nogmem`, a 15-minute wake/blank soak gave 1 GPU fault and 0 hangs (before: about one fault a minute). A burst of faults in the first 10 s of boot, before GNOME Shell starts, is separate and harmless.

## GPU fault hunt, 2026-11-08 (in progress)
- Faults reproduce reliably during GNOME session start (about 10 per gdm restart), so a gdm restart is a faster reproducer than the shrink soak. The login screen alone does not fault.
- With Mesa logging (FD_BLITLOG), each 64 KiB fault window holds the start of a small UBWC colour texture (offset 0x1000) or the end of a depth buffer that Mesa had just put in or taken from its BO cache. None of the GMEM blits went outside its buffer, so the earlier "restore reads past the end" theory does not hold.
- The kernel will not purge a buffer that a submit uses, and it rejects submits that use DONTNEED buffers. So the GPU is reading a buffer that is not attached to the submit (a use-after-free in Mesa), not a kernel bug.
- The msm `rd` debugfs capture keeps stale submits from the previous reader in its FIFO, and it misses most submits. Use it only for short, fresh captures; cffdump (built on the phone with -Dtools=freedreno) decodes it.
- Until the fix lands, the phone runs with `FD_MESA_DEBUG=nogmem` (unit/gpu/nura-gpu.conf).

## GPU fault root-cause work, 2026-11-08 (solved)
- **Fast reproducer:** restarting gdm gives about 10 faults during the first seconds of the GNOME session (`out/probes/gpuflag.sh "<FD_MESA_DEBUG>"`).
- **Debug-flag bisection** (faults per login):

  | Setting | Faults |
  |---|---|
  | baseline | 10 |
  | `noubwc` | 15 |
  | `nolrz` | 10 |
  | `serialc` | 10 |
  | `flush` | 1 |
  | `inorder` | **0** |

  Batch reordering is needed to trigger the faults.
- **Kernel debug patch `extra-msm-vmdbg.py`** (temporary; `msm.vmdbg=1`): it keeps a ring of GPU pagetable map, unmap and alloc operations. On a fault it prints the entries in the 64 KiB window, the in-flight submits with their overlapping buffers, and CP/RB registers.
- **What it shows:** each fault window holds a buffer that the running submit just mapped. It starts right after the unmapped tail of a buffer that is not used yet (usually the depth buffer of a new offscreen FBO, which the next submit attaches correctly). So the CCU reads *before the start* of an in-use render target.
- **Ruled out:**
  - Mesa attach bugs. Runtime checks of every `.bo` register write (`FD_ATTACHLOG`) and every cross-submit IB jump never fired.
  - Mesa's ring heap.
  - Kernel pin timing.
- **Stall-on-fault capture (owner approved, one login):** `msm.stall_on_fault=1` at runtime, crash dump decoded with Mesa's `crashdec`. The SMMU really reports the access at an exact 64 KiB boundary (FAR 0x110690000). The pass at fault drew to MRT0 0x110695000 (flag 0x110694000), depth 0x11069f000 (flag 0x11069e000), all in that 64 KiB block; the block start 0x110690000 was the unmapped tail of another buffer. The GPU recovered (one hangcheck), as expected with stall on.
- **Root cause:** in GMEM passes the A640 CCU issues a read at the 64 KiB-aligned start of the block that holds a bound render target. msm packs GPU VAs at 4 KiB, so that block start often belongs to a different buffer that is not in the running submit and so is unmapped. Batch reordering makes "neighbour below not yet used" common, which is why `inorder` hid it. Not a Mesa bug: gallium freedreno does not choose VAs on this kernel (no VM_BIND), the kernel does.
- **Proof (A/B in one boot, runtime switch):** 4 KiB alignment 10 and 10 faults per login; 64 KiB alignment 0, 0, 0, 0.
- **Fix:** `pmaports/kernel-src/extra-msm-va-align.py`: kernel-managed GPU VAs are aligned to 64 KiB, falling back to 4 KiB when a caller asks for a tight fixed window.
- **Trap hit on the way:** unconditional 64 KiB alignment made `a6xx_gmu_init` fail with -ENOSPC (the GMU uses tight fixed windows). The GPU never bound, GNOME fell back to llvmpipe, and "0 faults" looked like success. Always check `gpu_driver`/`gpu_render` (FD640, not llvmpipe) before trusting a zero-fault count.
- **Results on the fixed kernel (GMEM on, Mesa unchanged, RAM boot):**
  - 0 faults at boot, in 3 logins, in the GMEM stress reproducer (all 3 modes) and in the full test suite; 0 hangs;
  - glmark2 off-screen: GMEM 516-651 (mean of 7 about 565) vs nogmem 448-646 (mean of 6 about 542), baseline 534. Within noise; off-screen glmark2 does not show the GMEM bandwidth win;
  - full suite: only the known microphone boot race failed.
- **Flashed 2026-11-08** (`out/boot-flash.img`; previous `boot-flash-prev.img`, older `boot-flash-prev2.img`). nogmem drop-in removed from the phone; full suite on the flashed kernel: 0 GPU faults, 0 hangs, glmark2 534; only the microphone race failed.
- **Debug patch** moved out of the build to `out/probes/extra-msm-vmdbg.py.disabled`; the three msm files were restored from `/work/k.tgz` in the build volume.

## Upstream-form camera code, 2026-11-09
- CAMSS now uses its own `CAMSS_8150` version and resources
  (`kernel-src/camss-sm8150-up.py`, also the linux-media patch): all four
  CSIPHYs/CSIDs/VFEs from the stock DT, SM8150 camcc rates (cphy_rx 400 MHz,
  CSIPHY timer 300 MHz, CSID 400-600, IFE 400-950, IFE lite 320-600) and
  camnoc_axi at 400 MHz set by the driver. The DT no longer needs any
  assigned-clocks for CAMSS: tested both ways, the slow AHB rate (left at
  19.2 MHz by camss) does not matter.
- The old shortcut also switched **SM6150** to the SM8150 CSIPHY table; the
  upstream version keeps SM6150 untouched.
- Trap: the 7.0 tree's `csiphy_is_gen2()` list differs from linux-next (no
  CAMSS_6350), so a text match on the case list silently missed and the
  PHY was programmed as gen1: streams start, CSID gets 1 IRQ, no frames.
  The patch script now inserts after `case CAMSS_6150:` inside that function
  and asserts both CSIPHY cases exist.
- Sensor supplies renamed to the upstream names `vdda`/`vddd`/`vddio`;
  lens node is `camera-lens@3e` with an optional `vdd-supply`.
- linux-next changed `set_fmt`/`get_selection` to take a
  `const struct v4l2_subdev_client_info *`; the upstream copies have it,
  the 7.0 tree copies do not.
- Kernel AI policy (`Documentation/process/coding-assistants.rst`): no
  Signed-off-by from the assistant, the human sends; AI help stated in the
  changelog. Series and status: `upstream/`, `UPSTREAM.md`.

## NFC, 2026-11-08
- I2C9 (`a84000`) needs `&gpi_dma1` enabled, or geni_i2c defers forever ("Failed to get tx DMA ch"). With it enabled, `nxp-nci-i2c` probes and `nfc0` appears (RAM-boot tested).

## Assistant key helpers (nura-keys), 2026-11-08
- Built-in input filter (`CONFIG_INPUT_NURA_KEYS`). Off by default; configured in `/etc/nura/keys.conf` and applied by `nura-keys.service`.
- RAM-boot test results:
  - `power_key=1` turns Assistant presses into KEY_POWER from the `nura-keys` device; with 0 the key is untouched.
  - `reset_combo=1`: a 1 s Assistant + Volume Down hold does nothing; holding past `reset_hold_ms` calls `emergency_restart()`. The phone restarted after 3 s in the test.
- The RAM-boot test image reboots by itself when no SSH session stays open (testwd). Keep `g8x 'exec sleep 3000'` running during tests, or later commands silently run on the flashed kernel after a reboot.

## Small features and USB-C DisplayPort, 2026-11-08
Stock LG device tree: decompile from the backup (`sdf11-boot_a` gives the
SoC dtbs; `sdf41-dtbo_b` holds 9 overlays, `dtbo_0` is mh2lm rev 1.0).
- **Hall sensor:** none for flip covers. The only Hall inputs are for the
  DualScreen case (`ds2_smart_cover` on TLMM GPIO 3, `ds2_cover_display_back`
  on GPIO 121). GPIO 3 is in the TrustZone-reserved range `<0 4>`, so it
  cannot be read. Not added.
- **Charger:** already reports status, capacity, voltage, current and
  temperature; the PM8150B Type-C port now also adds a TCPM power supply.
- **USB-C DisplayPort (RAM-tested, needs a monitor to finish):**
  - Stock: `sde_dp` with `qcom,dp-usbpd-detection = <&pm8150b_pdphy>`, AUX over
    SBU through a GPIO switch (`qcom,aux-en-gpio` 42, enable when low;
    `qcom,aux-sel-gpio` 148 for the flipped plug). The FSA4480 is disabled on
    this board. LG's own SBU switch (GPIO 87, power GPIO 119) and the UART
    select (GPIO 35) were left as the bootloader set them (87 high, 119 high,
    35 high). If AUX fails with a monitor, these are the first suspects.
  - Mainline wiring (DTS): `pm8150b_typec` connector (dual power role, try
    sink, 5 V 3 A sink / 5 V 1.5 A source, DP alt mode SVID ff01),
    `gpio-sbu-mux` on 42/148, `usb_1_qmpphy` mode and orientation switch,
    `mdss_dp` with 2 lanes, dwc3 `otg` + `usb-role-switch` (still high-speed).
    `extra-typec-dp.py` builds `TYPEC_MUX_GPIO_SBU` and `TYPEC_DP_ALTMODE` in;
    the old `.ko` copies were removed from the rootfs (they printed
    "Driver 'gpio_sbu_mux' is already registered").
  - Verified with the Mac on the cable: SSH over USB still works (TCPM picks
    sink + device), orientation detected, PD contract 3.0 A, `DP-1` connector
    present, alt mode registered. Not verified: an actual monitor.
  - Pre-existing, not from DP: one boot WARNING `disp_cc_mdss_pclk0_clk_src:
    rcg didn't update its configuration` during the display bind.
- **Boot slot marking:** `qbootctl.service` does it now; the old
  `nura-boot-ok` must stay disabled (I wrongly re-enabled it once; the
  `boot_slot_successful` test caught it).
- **New tests:** `gyroscope`, `nfc_controller`, `usbc_port_and_dp`.
- **Flashed** as build #39 (previous: `boot-flash-prev.img` = GPU fix,
  `boot-flash-prev2.img`). Full suite: 46 pass, only the mic race failed.
- **Checking DP:** a Mac cannot take video in over USB-C, so use a monitor
  or a USB-C-to-HDMI adapter into a TV or an HDMI capture stick (then OBS on
  the Mac). `out/probes/dpshot.sh` uses `gnome-screenshot` (installed), which
  captures every monitor GNOME drives.
- **First monitor test (Dell Thunderbolt dock, 2026-11-08):** PD contract and
  DP alt mode were fine (pin assignment D, HPD 1), but `qcom-qmp-combo-phy:
  phy initialization timed-out`, so DP-1 stayed disconnected and the dock's
  USB hub failed (`connect-debounce failed`). Cause: our DTS fed the QMP PHY
  PLL from l5a; stock uses pm8150 l18 (912 mV), and l18a was off (0 users).
  Fixed to `vreg_l18a_0p8` (never noticed before: USB ran high-speed only,
  so the QMP PHY was never initialised). Test image `out/boot-dp2.img`.
- `nura-usb-replug` unbound the gadget while the port was a USB host and
  could not rebind it, which would leave USB SSH dead after unplugging a dock.
  It now does nothing in host mode and rebinds the gadget in device mode.
- Phone over Wi-Fi: `out/probes/g8xw` / `rsw` (192.168.2.124); mDNS name
  `g8x` is advertised but did not resolve from the Mac.

## Rotation, blank screen, Assistant key, 2026-11-08 (late)
- **Auto-rotate was locked** (`org.gnome.settings-daemon.peripherals.touchscreen
  orientation-lock` = true); unlocked. The Quick Settings "Auto Rotate" tile
  exists (Mutter `PanelOrientationManaged = true`).
- **Rotation was 180 degrees off.** iio-sensor-proxy: y > 0 is "normal",
  x < 0 is "left-up" (atan2 checks in orientation.c). The libssc
  accelerometer already gives Android axes that match, so the earlier full
  flip mount matrix was wrong. Now identity
  (`device-lg-mh2lm/sensors/81-lg-mh2lm-accel-mount.rules`).
- **Black screen after rotating** was the backlight at 0, not a crash.
  GNOME Mobile's `org.gnome.Shell.SensorDaemon` auto-brightness: a hand
  over the light sensor while rotating made the lux swing 4-208 several
  times a second; a stale animation timer ran after its fields were deleted
  ("Source ID ... was not found"), `_curPerceived` became NaN for good and
  every later write ended at 0. Patched with NaN guards
  (`pmaports/upstream-patches/sensordaemon-autobacklight-nan-guard.py`,
  rebuilds the gresource; original kept as `.gresource.orig`). A package
  upgrade of gnome-shell-mobile will undo it: re-run the script.
- **Assistant key:** `POWER_KEY=1`, `RESET_COMBO=1` (hold Assistant + Volume
  Down 8 s to restart, in the kernel) in `/etc/nura/keys.conf`.
- **USB-C DisplayPort works (RAM boot, 2026-11-08 late):** with the PHY
  supply fixed, HPD reached msm_dp (`msm_dp_hpd_plug_handle`) but every
  AUX read timed out (-110). Cause: TLMM GPIO 35 (stock
  `lge,uart-sbu-sel-gpio`) is left high by the bootloader, routing SBU to
  LG's debug UART. Driving it low (GPIO 87 kept high) gave `DP-1 connected`,
  modes up to 3840x2160 from a Samsung U32R59x behind a Dell dock, and GNOME
  extended the desktop onto it. Now GPIO hogs in the DTS
  (`out/boot-dp3.img`). Found by toggling lines live with libgpiod
  (`gpioset -c gpiochip3 -z 35=0`, TLMM is gpiochip3) and re-entering the
  alt mode (`echo no/yes > /sys/class/typec/port0-partner/port0-partner.0/active`).
- Still open: the QMP PHY USB3 init still times out and the dock's USB hub
  fails enumeration (`usb1-port1: connect-debounce failed`), so dock
  keyboard/mouse/Ethernet do not work yet. GNOME Mobile shows only the
  background on the external screen (it extends the desktop; apps can be
  moved there but the mobile shell has no desktop UI on it).
- **Still no picture through the Dell Thunderbolt dock** (2026-11-09):
  link training passes (HBR2 x2), AUX reads work, EDID (Samsung U32R59x)
  read, DPU scans out (crtc-1, frames counted), tried 3840x2160 (too much
  for 2 lanes: needs ~12.8 Gbit/s, link gives 8.64), 2560x1440, 1920x1080,
  30 and 24 bpp (EDID override via debugfs `edid_override`): monitor stays
  in standby. Dock DPCD: rev 1.2, byte 5 = 0x05 (downstream port present,
  type HDMI/DVI/DP++), byte 7 = 0x83 (3 ports), so it is a DP-to-HDMI
  converter/MST hub. Next: test a direct USB-C-to-HDMI/DP adapter to
  separate phone vs dock. Kernel still lets GNOME pick 4K60 that 2 lanes
  cannot carry (mode filtering to fix). `out/probes/dpmode.py WxH` sets the
  DP mode through Mutter D-Bus.
- **Upstream bug:** reading `/sys/kernel/debug/dri/1/DP-1/dp_test_active`
  (and `dp_test_data`, `dp_test_type`) oopses (NULL deref in
  `msm_dp_test_active_show`) when no test is set up. Do not read them.

## Auto-rotate root cause, 2026-11-09
- iio-sensor-proxy attaches every SSC sensor to the **fastrpc-adsp** misc
  device (`G_MESSAGES_DEBUG=all`: "Found SSC accelerometer at
  .../misc/fastrpc-adsp"). All earlier mount-matrix rules targeted
  fastrpc-sdsp and were never applied, so every rule change looked the same
  to the user (always 180 degrees off). Correct rule:
  `KERNEL=="fastrpc-adsp"`, `ACCEL_MOUNT_MATRIX=-1,0,0;0,-1,0;0,0,1`.
  Verified by the user: portrait and both landscapes right.
- The nura-gyro uinput device (INPUT_PROP_ACCELEROMETER) was being taken
  as the accelerometer; `unit/gyro/61-nura-gyro.rules` clears
  ID_INPUT_ACCELEROMETER for it.
- To debug rotation: `out/probes/rotlog.sh` logs proxy events, Mutter's
  DSI-1 transform and raw accel every 2 s while the user moves the phone.
- Pocket guard no longer inhibits gpio-keys while the Assistant key is the
  power key (it could not wake the screen with a hand over the sensor).
- The earlier "Screen rotation (fixed 2026-11-08)" note in section 6 was
  wrong: that rule never applied.
- **Flashed 2026-11-09** (`out/boot-flash.img`: PHY supply l18a, SBU GPIO
  hogs). Full suite on the RAM boot: 46 pass, 0 fail. Previous images:
  `boot-flash-prev.img`, `boot-flash-prev2.img`.

**Auto-brightness stopped (2026-11-09).** One boot the SLPI never published
its QMI sensor core service (400 on node 9; `qrtr-lookup` showed nodes
0/1/5/10 only), so iio-sensor-proxy looped "No sensors" and GNOME's
SensorDaemon logged "Invalid release of sensor ambient-light". Same kernel
worked the boot before and after: an intermittent SLPI start race. A hot
`remoteproc0` stop/start brings service 400 back but fastrpc-sdsp fails to
re-probe (SCM assign -22), so the sensors still don't work: reboot instead.
The `sensors` test group now checks for service 400 and an `auto_brightness`
test checks the proxy, `ambient-enabled` and the SensorDaemon errors.
Boot alert added: `unit/sensors/nura-sensor-check(.service)` waits up to 90 s
after graphical.target for service 400; if missing it logs an error and
shows a critical GNOME notification asking for a restart. Alert path tested
with a fake `qrtr-lookup`.

**Sensor auto-recovery (2026-11-17).** The SCM -22 re-probe failure above is
already fixed in the 7.0 kernel: 0001 carries "sdsp assign once" in
fastrpc_rpmsg_probe since build #67 (the extra-fastrpc-sdsp-once.py script is
the 7.4-rc1 form), so no new kernel patch was needed. A hot SLPI restart now
works, but only in this order: stop iio-sensor-proxy, nura-gyro and
hexagonrpcd-sdsp; `echo stop`/`echo start` to remoteproc0 (`slpi`); wait for
/dev/fastrpc-sdsp and service 400 (about 2 s); start hexagonrpcd-sdsp; after
3 s start the clients. Restarting hexagonrpcd after the SLPI is already up
fails: the new SLPI reads its registry through the old hexagonrpcd, the restart
cuts that off ("Unsupported handle"), and every sensor stays silent even after
the clients restart. iio-sensor-proxy segfaults when stopped after a lost SLPI
(harmless, systemd restarts it). nura-sensor-check now does this recovery (2
tries) and alerts only if it fails; `NURA_SENSOR_FORCE=1` forces it for
testing. Tested on a watchdog RAM boot of the installed r7 kernel: forced
recovery twice in one boot, sensors group 7/7 after each. Once, after an
earlier recovery in the wrong order, a third SLPI start in the same boot timed
out (`start timed out`, -110) and stayed offline; the script then retries once
and alerts. Root cause of the missing service 400 at boot is still unknown.

**Idle drain (2026-11-09).** About 1.35 W screen-off (9%/h, 11 h full to
empty): auto-suspend is off because the power button is broken. CPUs reach
core sleep only; there is no cluster idle state. nura-gyro streamed 25 Hz
with no reader (8% CPU, SLPI awake); it now streams only while its event
node is open. qcom_smbx has writable `current_max` and `status` but no
`charge_control_*_threshold`, which UPower/GNOME need for a charge limit.

**Charge limit (RAM-boot tested 2026-11-09).** `extra-fg-charge-limit.py` adds
`charge_control_start/end_threshold` to the qcom_fg battery. Pausing suspends
the charger's USB input; USB data stays up, but the charger reports offline
and its status changes a moment later, so the driver re-reads it for 9 s.
Input is restored at probe and shutdown. UPower also needs a `CHARGE_LIMIT`
udev property on the battery or it reports "unsupported"
(`unit/battery/61-nura-charge-limit.rules`, 75-80%).

## Standby, suspend and hardware video, 2026-11-10

**Overnight drain.** 9.5 h from 22:27 to empty, about 1.3 W screen-off. With
the screen off the SoC never reaches AOSS sleep or CX collapse (qcom_stats
`aosd`/`cxsd` stay 0) and the ADSP almost never sleeps. Measured with
charging paused through the charge-limit attributes (USB data stays up), in
A/B steps of about +-50 mW: dropping `clk/pd/regulator_ignore_unused` ~0,
WCD934x MCLK released ~0, Wi-Fi off -150 mW, modem/Bluetooth/big-core cap
small. nura-gyro and nura-touch-guard each used ~1.5% of a core overnight.
Only suspend fixes the baseline.

**WCD934x MCLK v2 (rejected).** Letting MCLK stop and replaying the regmap
cache (`regcache_mark_dirty` when sysclk stops, `regcache_sync` when it
starts) released `ln_bb_clk2` but brought the silent mic back on a
codec-first boot and saved nothing. v1 (MCLK always on) stays. Test codec
modules by swapping them in `updates/` with a backup in `/var/lib/`.

**Suspend (s2idle) works; Wi-Fi was the crash.** Method: `pm_test` stages
(freezer passed, devices crashed), then unbinding driver groups before a
devices-stage test, each from a RAM boot (`cycle.sh`-style loop). Culprit:
ath10k_snoc when the system suspends with Wi-Fi up; with the radio off every
stage and real s2idle pass. `unit/suspend/nura-wifi-sleep` (systemd-sleep
hook) rfkills Wi-Fi before suspend and unblocks it after; NetworkManager also
takes wlan0 down first. 20 min of s2idle cost 1% (38 -> 37) against about 3%
awake; resumed by RTC. Wake sources: Volume Up and Assistant (gpio-keys),
modem, IPA, RTC, charger. Volume Down (resin) is not a wake source.
GNOME now suspends after 5 minutes idle on battery
(`90_nura-g8x.gschema.override`).
- pstore/ramoops comes back empty after a watchdog reset: a crash in suspend
  leaves no log. Bisect instead.
- Open SSH sessions hold a logind *block* inhibitor, and polkit refuses
  `--check-inhibitors=no` even for root. Suspend tests over SSH: use
  `rtcwake -m freeze` (bypasses logind) or let all sessions close.
- With no SSH session the RAM-test image's testwd reboots after 120 s; that
  looked like suspend crashes at first.

**Hardware video (Iris1): H.264 and HEVC decode work (RAM-boot tested 2026-11-10).**
`extra-iris-sm8150.py` replaces 7.0's iris driver with CFM880/nabu-iris
(Xiaomi Pad 5, SM8150, commit 6323e31; port fix: `v4l2_fh_add/del` take the
file) and sets HW_CTRL_TRIGGER on the MVSC GDSC; `video-fragment.dtsi` adds
the node (firmware `qcom/sm8150/lg-mh2lm/venus.mdt`, LG's `venus_mem` at
0x98000000 is right: LG's dtbo moves it there). 720p H.264: 90 frames in
about 1 s through `/dev/video14` (stateful V4L2 decoder); the VPU powers off
5 s after the last user; suspend/resume and a decode afterwards work.
- **Crash found: power-collapse race.** The first open reset the phone with
  no log. Streaming `dmesg -w` to the Mac over SSH, with every `dev_dbg`
  turned into `dev_emerg` + 300 ms pause, showed the sequence: firmware and
  HFI init fine, then "power collapse", then a doorbell write -> reset. The
  idle worker collapses the VPU when no session is listed, but `iris_open()`
  lists its session only after core init, which drops `core->lock` while
  waiting for the firmware. Fix: an open-in-progress counter (`pc_hold`)
  that the worker respects. Firmware boot is allowed by default now.
- Debug method for instant resets with no log: stream `dmesg -w` over SSH
  and slow the suspect path down; pstore does not survive the reset.
- Disabling power collapse (`power_collapse=0`) also avoids the crash but
  leaves the video PLL, GDSCs and MMCX on forever (standby drain).
- Status per codec (RAM boot, same image): H.264 decode good (v4l2-ctl and
  GStreamer `v4l2h264dec`); HEVC decode through GStreamer `v4l2h265dec`
  reset the phone (v4l2-ctl only fed one frame: it has no HEVC/IVF frame
  parser); VP9 untested. H.264 and HEVC encode produce valid streams with
  chroma bands even with input padded to the 736-row layout the driver
  reports, and the phone reset a few seconds after encoding. The encoder node
  is hidden unless `enable_encoder=1`. The DT node stays off by default and
  `out/boot-video-flash.img` is not flashed.
- With the module autoloading, the codec takes `/dev/video0/1`; find it by
  name (`qcom-iris-decoder`). Run depmod after copying into `updates/`.
- The fixed module sits in `updates/` on the phone; without the DT node it
  never binds, so the flashed system is unaffected.
- Follow-up the same day: HEVC decode works too. The "HEVC crash" came from
  test artifacts: a raw `.h265` file that `h265parse` rejected, and
  unloading the module after a session error (rmmod/modprobe after a
  failed session resets the phone; apps never unload it). With MKV clips
  through `matroskademux ! parsebin ! v4l2h26xdec`, a sequence of rapid
  opens, H.264, HEVC, VP9 (rejected), H.264, HEVC passes and the phone stays
  up. VP9: LG's firmware answers with session error 0x1004, so VP9 is no
  longer listed (`enable_vp9=1` to try).
- Encoder: an H.264 encode is correct (frame 0 checked) and completes, but
  about 20-30 s after the encoder's power collapse the phone hangs silently
  and the 30 s hardware watchdog resets it. Decode followed by power
  collapse never did. Suspect: powering down the encoder core (vcodec1).
  Encoder stays hidden (`enable_encoder=1`).
- The fully logged build (every dev_dbg as dev_emerg, no pause) changes
  timing enough to hide some failures; the 150 ms-pause build makes the
  firmware time out (-110). Compare against the plain module each time.
- Auto-suspend gotcha while testing: with charging paused by the 80% limit,
  the phone counts as on battery and suspends after 5 min without an SSH
  session. Hold a session open (`g8x 'exec sleep 3000'`).

### Server mode and the awake idle drain, 2026-11-10

- Auto-suspend is off again (`sleep-inactive-battery-type='nothing'`): the phone runs as a 24x7 server, and with the charge limit holding it counts as on battery even on the cable.
- What blocks deep sleep (aosd/cxsd stay at 0) while awake: the modem, cDSP and SLPI all sleep; the ADSP is awake about 96% of the time with no PCM open and the SLIMbus NGD runtime-suspended.
- Second blocker: the WCD934x MCLK fix keeps the PMIC clock `ln_bb_clk2` enabled forever (`extclk` of 217:250:1:0). Any LN_BB vote keeps the crystal (CXO) on, so aosd/cxsd are blocked even if the ADSP sleeps.
- Do NOT `echo stop > /sys/class/remoteproc/remoteproc3/state` (ADSP) at runtime. The stop wedged in the clock framework: gnome-shell was stuck in clk_set_rate, storage was stuck in blk_mq, pid 1 and journald were in D state, and sudo hung. The watchdog did not fire. Recovery needed a manual reboot to fastboot and then `fastboot reboot`.
- Next options: keep the ADSP from booting (no audio, for headless server use), or rework the mic fix so MCLK is released when no stream is open, then find what keeps the ADSP awake.
- Measured (2026-11-10, screen off via bl_power=4, charging paused at the 80% limit, USB attached, 90 s averages): no sound card (snd_soc_sm8150 blacklisted) about 940 mW, with the ADSP asleep 90/90 s and ln_bb_clk2 off. Normal boot about 976 mW, with the ADSP awake 0/90 s and ln_bb_clk2 on. Saving about 35 mW (4%), so audio is NOT the idle drain. Loading the card alone (no stream) keeps the ADSP awake.
- Even with the ADSP asleep, aosd/cxsd stay at 0, so another blocker remains (USB attached is the prime suspect). The ~0.95 W baseline is mostly elsewhere (CPU/CX rail, display controller, modem, Wi-Fi).

### Per-block idle profile and the camera rails, 2026-11-10

Profile (screen really off via Mutter PowerSaveMode=3, charging paused by setting the charge thresholds to 40/45, 60 s per step, ±40 mW). Baseline 977 mW. Wi-Fi off −100 mW. Bluetooth, modem disable, big cores offline, and stopping sensors and nura helpers were all within noise. CPUs were in core power collapse 96% of the time, at about 220 timer IRQ/s. So the floor was hardware, not software.

- **Camera rails were always-on (the main finding).** `camera-fragment.dtsi` kept all 9 camera fixed regulators `regulator-always-on`, left over from the CCI scan stage, and imx363 had no supplies wired. Removing always-on and giving imx363 `vana`/`vdig`/`vif` (cam_rn_avdd, cam_rn_dvdd, L1C) cut idle draw from about 977 mW to about 684 mW (−290 mW, 30%), on a RAM-booted test image. All 3 cameras still capture 30 frames, and the rails turn off again afterwards. The lens rail (afvdd) stays on, held by the lens driver. The rear MVDD rail has no consumer and stays off.
- Method traps: the charge limit resumes charging below its start threshold mid-run, so set thresholds below capacity for the whole profile and restore them on exit. `nohup` jobs started over SSH die when the session closes (logind), so use `systemd-run --unit=…`. On this SoC the deep CPU idle state is cpuidle `state1`. `bl_power=4` turns off only the backlight, not the display pipeline.
- Still open: PMIC bucks s8c/s5a/s6a run in forced-PWM ("fast") mode. ufs_card_gdsc is on with no card. aosd/cxsd are still 0. The lens driver holds afvdd while idle.

### Unplugged run with the camera-rail fix, 2026-11-10

Logged by `unit/powerlog/nura-powerlog` (systemd-run unit, a CSV line every minute) over 64 min off USB. Conditions: screen off, Wi-Fi connected at about −59 dBm throughout, auto-suspend off.

- Average draw 609 mW (range 513–925); capacity went 79→76%. That's about 4.7%/h, so about 21 h from full as an always-on server (it was about 9.5 h overnight before).
- aosd/cxsd/ddr were still 0 off USB, so USB was not the deep-sleep blocker. The ADSP was asleep 0% of the time (held by the sound card, see above). cDSP and SLPI were asleep 100% and the modem 91%. The CPUs were about 98% in power collapse.
- Logger bug: awk `printf "%d"` overflows above 2^31, which made the summed cpuidle time read as 4%. Fixed with `%.0f`.
- Next lead for whole-SoC deep sleep: why loading snd_soc_sm8150 alone (no stream) keeps the ADSP awake, plus the WCD MCLK (`ln_bb_clk2`). Measured on USB earlier, audio cost only about 35 mW, but CX collapse may be worth more now that the camera rails are off.

### Chasing whole-SoC deep sleep, 2026-11-10

- Without the sound card and qcom_iris, and with the `*_ignore_unused` flags dropped (RAM test image, 32 min unplugged): aosd/cxsd were still 0, at about 625 mW (vs 609 mW for the normal image). So audio and video decoding cost about nothing off USB, and fixing them is not worth it for idle power.
- **XO blocker: Wi-Fi.** ath10k_snoc keeps `rf_clk2` enabled (`cxo_ref_clk_pin`) for as long as the driver is bound. An enabled RPMh RF clock buffer keeps CXO on, so aosd can't happen while Wi-Fi is up. A server needs Wi-Fi, so this is the floor unless the WCN3990 XO vote can be dropped while the link is idle (downstream handles it in firmware/icnss; nothing in mainline).
- **CX blocker: display clocks.** With the screen off (DPU, DSI and MDSS runtime-suspended), dispcc still has `disp_cc_pll1 → mdss_mdp_clk` (200 MHz) enabled, held by the display-controller consumer, and keeps `mmcx` at level 64. This is not the bootloader: it persists without clk_ignore_unused. It looks like an enable leak in msm DPU/MDSS. Not chased further, since XO stays on anyway.
- qcom_iris has runtime PM control forced `on` (it does its own power collapse). ufs_card_gdsc stays on with no card.
- Conclusion for server use: about 0.6 W unplugged with Wi-Fi on is close to the floor on mainline. Real gains now need Wi-Fi XO handling (hard) or suspend.
- **Second pass (same day, user: "Android deep-sleeps with Wi-Fi") corrected the above:**
  - **Wi-Fi does not need `rf_clk2`.** RAM test with `clocks`/`clock-names` deleted from `&wifi` (`pmaports/power-fragment.dtsi`, `POWER=1 build-dtb.py`): WCN3990 associates on 5 GHz, pings, ath10k happy, rf_clk2 count 0. Both clocks are optional in ath10k_snoc; the chip requests XO by its own pin, as on Android.
  - **The display "leak" was wrong.** clk_summary's first column is not what `clk_enable_count` in debugfs says: the MDP clock and PLL1 have software count 0 with the screen off (ftrace: MDSS enables/disables balance). PLL1 shows hardware-on only. Use `/sys/kernel/debug/clk/<clk>/clk_enable_count`, not clk_summary, to find holders.
  - **UFS leaked a CXO reference per runtime-PM cycle** (kernel bug): `ufs_qcom_enable_lane_clks()` enables the bulk clocks (all UFS clocks, ref_clk = CXO) unconditionally, while the disable is guarded by `is_lane_clks_enabled`. Runtime resume enables twice (ufs_qcom_resume + setup_clocks PRE_CHANGE in hibern8), suspend disables once: `bi_tcxo` count climbed ~1 per 10 s forever. Fix: `kernel-src/extra-ufs-lane-clk.py` (guard the enable). Verified: count returns to its idle value. Upstream candidate.
  - **Finding XO holders:** a parent's enable_count includes its enabled children, and the `clk:clk_enable` tracepoint fires only on 0→1. Count references with kprobes instead: `kprobe_event=p:ce,clk_enable,n=+0(+0(+0($arg1))):string;p:cd,clk_disable,...` plus `trace_options=stacktrace` and a dummy `trace_event=clk:clk_set_rate` (without it the ring buffer stays at 7 KB). Tally net +/- per caller (`out/probes` tally.awk). Cmdline limit is 511 bytes.
  - **Remaining apps-side XO holders:** Bluetooth UART (`gcc_qupv3_wrap2_s3_clk` via gpll0; hci_qca keeps the serdev port and its clock open while BT is registered; Android gates it in IBS sleep), the WCD934x MCLK (`ln_bb_clk2`, held on purpose by our mic boot-race fix `extra-wcd934x-mclk.py`; unbinding the codec leaks it), and the USB HS PHY while USB is bound (expected when plugged). With USB+PHYs unbound, BT removed and audio blacklisted, `bi_tcxo` reached 0, but aosd/cxsd still 0.
  - **Next blocker: MMCX level 64 in the sleep set**, voted by dispcc (`disp_cc_mdss_ahb_clk` stays prepared, consumer the DP controller `core_iface`) and videocc (runtime active with no prepared clocks). Not fixed yet.
  - Test-image watchdog: `nura-testwd` needs an SSH session *open*, not just recent; hold one (`g8xw 'sleep N; …'`) across waits or the phone reboots to boot_b mid-test.

### Deep sleep, third pass (2026-11-10/11, paused, nothing flashed)

All RAM-tested only. Kernel scripts in `pmaports/kernel-src`, DT in `pmaports/power-fragment.dtsi` (`POWER=1 build-dtb.py`).
- **DSI PHY kept dispcc awake** (`extra-dsi-phy-pmclk.py`): `pm_clk_add()` prepares the "iface" clock (disp_cc_mdss_ahb_clk) for the device's lifetime, and a prepared clock keeps its clock controller runtime-active. dispcc then holds MMCX at 64 in the sleep set. Fixed by enabling/disabling the clock in the PHY's own runtime PM callbacks. With it, dispcc suspends with the screen off. Affects every mainline MSM DSI user. Upstream candidate.
- **iris forbade runtime PM** (legacy VPU5), so its fw_devlink kept videocc active, which held the MMCX vote. `extra-iris-zrpm.py` allows runtime PM only while pc_work has collapsed the VPU, and calls `pm_runtime_forbid()` before power-up *outside* core->lock (the resume callback takes it). H.264 decode stays good (3 runs of 90/90 frames) and the device re-suspends.
- **Never `rmmod qcom_iris`.** The pending pc_work fires after unload and hard-resets the phone about 30 s later.
- With Wi-Fi/UFS/DSI/iris fixed, plus Bluetooth removed, USB and its PHYs unbound and the audio card blacklisted, `bi_tcxo` reached 0 and MMCX perf 0, but aosd/cxsd/ddr were still 0.
- **Interconnect boot votes are never released on SM8150.** Providers without get_bw start every node at INT_MAX until *all* providers have called `icc_sync_state()`. qnoc-sm8150 has no `.sync_state`, so DDR and every NoC stay at max bandwidth forever, in the sleep set too. Simply adding sync_state crashes the phone instantly: sm8150.dtsi lacks bandwidth votes for UFS and the QUP engines (power-fragment now adds them: ufs-ddr/cpu-ufs; qup-core/config/memory on i2c4/9/17 and uart13, all active-only; a QUP->DDR path doubles as qup-core because bcm_qup0 sits on the QUP master nodes).
- Bisect with the debug knob (`out/probes/extra-icc-reset-knob.py.disabled`; copy it into kernel-src to use, never flash; `out/probes/iccbisect.sh`): every provider can drop its boot vote except **compute_noc (1720000)**, which kills the phone instantly (cDSP). Loading qcom_iris *after* the votes were released also crashed it; next run was to load iris first, then release, then measure aosd.
- Reboot-to-bootloader sometimes misses fastboot: shutdown can hang (gnome-shell unkillable) until the hardware watchdog resets the phone, or fastboot just takes longer. ramtest.sh now waits 90 s.
- The nura-kbd build tree still contains the knob patch. Rebuild with a clean tree (re-extract) or remove it before building a flash image.

## USB-C dock: display, USB and docked mode, 2026-11-12 (works)
Tested with a Dell Thunderbolt dock (in DP alt mode, pin assignment D: 2 DP
lanes + USB3) and a Samsung U32R59x on the dock's DisplayPort output.
Flashed to boot_b as build #66 (`out/boot-flash.img`, previous #53 in
`out/boot-flash-prev.img`; #53's modules backed up on the phone in
`/var/lib/nura-mods-prev-53`).
- **Monitor in standby although the link trained** (seen 2026-11-09):
  `qcom,sm8150-dp` falls back to `qcom,sm8350-dp`, whose descriptor turns DP
  widebus on. Stock SM8150 never sets `qcom,widebus-enable`. Fix:
  `extra-dp-sm8150.py` gives sm8150 its own descriptor with widebus off. After
  it the dock reports the stream in sync (DPCD 0x205 = 01, 0x202 = 77, no
  symbol errors) and the monitor wakes up.
- **Monitor black, every GNOME frame rejected** (`Page flip failed:
  drmModeAtomicCommit: Invalid argument`; drm.debug: `[PLANE:44:plane-0]
  switching CRTC directly`). DPU gives every plane `possible_crtcs` = all,
  and `dpu_plane_init_common()` even ignores its argument and passes 0xff.
  Mutter picks the first primary plane that fits a CRTC, i.e. plane-0 (the
  panel's) for DP too. Fix: `extra-dpu-plane-crtc.py` binds primary and
  cursor plane i to CRTC i and passes the mask through. Check with
  `out/probes/planes.py`: primaries show 0b1, 0b10, 0b100.
- **The grey monitor that was not a bug:** with the phone panel primary,
  GNOME Mobile draws the extended monitor as an empty dark grey area (no
  wallpaper, no shell). A screenshot (`out/probes/dpshot.sh`) shows the same
  grey. Making the monitor primary switches GNOME to its desktop layout.
  `unit/dock/nura-dock` (user service `nura-dock.service`) does that on every
  hotplug: largest mode with at least 50 Hz (4K is only 30 Hz on 2 lanes of
  HBR2), scale 2 at 4K, phone panel to the right, applied as a temporary
  config so Mutter returns to the panel alone on unplug.
- **USB through the dock** (`phy initialization timed-out`, then
  `usb1-port1: connect-debounce failed`): 7.0's QMP combo PHY enables the USB3
  pipe clock only in `usb_power_on`. The Type-C switch to USB3+DP re-runs
  `com_init` without it, PHYSTATUS never clears and the error path turns the
  pipe clock off, which USB2 also needs (upstream comment: "In DP-only mode,
  the pipe clk is still required for USB2"). Fix: `extra-qmp-combo-pipeclk.py`
  (backport of the 2026 upstream change: pipe clock owned by com_init and
  com_exit). Result: dock hub at 5 Gbit/s and 480 Mbit/s, keyboard, mouse,
  USB audio, RTL8153 Ethernet at 1 Gbit/s (works without
  `rtl_nic/rtl8153a-3.fw`, which is not installed).
- Also in this build (device tree): dwc3 no longer limited to high speed;
  QMP supply names as on every mainline SM8150 board (vdda-phy l18a,
  vdda-pll l3c), l18a at stock 912 mV; GPIO 119 (LG SBU switch LDO) held low
  as stock does in the AUX state; LG's host-mode HS PHY tuning
  (`qcom,hsusb-phy-tune-host` 48 f0 2e 03 as femto-v2 properties). Kernel:
  `MDP_DP_PHY_INTF_SEL` = 0x41 written for sm8150 as stock SDE does (was 0;
  not the cause of anything seen, kept for parity), DP AUX chardev
  (`/dev/drm_dp_aux0`) and USB UAS enabled.
- How it was found: the DP controller's own test pattern
  (`out/probes/dptpg.sh`, registers at 0xae90a00) showed a checkerboard, so
  PHY, cable, dock and monitor were fine; a white mixer border (CTL1 layers
  border-only, LM2/LM3 border colour, CTL flush) also reached the monitor, so
  only GNOME's buffer was missing; drm.debug then showed the rejected commits.
  `out/probes/reg.py` reads and writes 32-bit MMIO through /dev/mem.
- **Traps hit:**
  - Reading MDP address 0xae6a000 (a hole, not a block) stalled the bus and
    the hardware watchdog reset the phone. Only touch addresses of blocks
    that are mapped and clocked.
  - DPU INTF `INTF_CONFIG` and `INTF_PANEL_FORMAT` read back 0x00800000 and
    0x2100 whatever is written, on DSI too: not a sign of a bug.
  - Writing `on`/`off` to the connector's debugfs `force` leaves it forced:
    restore with `printf unspecified > force` (and `printf reset >
    edid_override`), or DP stays "disconnected" with "panel edid read failed".
  - `drm_dp_aux` on 7.0 drops the dock's IRQ_HPD; re-enter the alt mode with
    `echo no/yes > /sys/bus/typec/devices/port0-partner.0/active`.
  - A test kernel that loads the root filesystem's out-of-date `qcom_iris`
    module crashes at boot: RAM-test new kernels with
    `modprobe.blacklist=qcom_iris` until their modules are installed.
  - macOS `tar` adds `._*` files; set `COPYFILE_DISABLE=1` when packing
    modules, or delete them on the phone before `depmod`.
  - The test watchdog reboots after 120 s without SSH; keep a Wi-Fi session
    open (`g8xw 'exec sleep 3400'`) when USB moves from the Mac to the dock,
    and reboot to fastboot over Wi-Fi when the phone is back on the Mac.
- Not in this build: `extra-icc-sm8150-sync.py` (interconnect sync_state with
  the compute-NoC keepalive, from the paused standby work) moved to
  `out/probes/*.disabled`; with the power fragment it stalled UFS.
- Full suite on the release kernel: 53 pass (after restoring GNOME idle-delay
  300, which the dock tests had set to 0), 0 GPU faults, 0 hangs.
- **Release v2026.11.12** (GitHub): bundle with boot.img, the 824 modules,
  services (now incl. nura-dock and the idle-aware nura-gyro) and UCM. The
  v2026.11.09 boot.img carried this phone's `pmos_boot_uuid`/`pmos_root_uuid`,
  so it could not find the root filesystem on any other phone. `install.sh`
  now writes `boot-local.img` with the UUIDs from the running phone's
  `/proc/cmdline` (same SHA1 header rewrite as `out/probes/recmd.py`;
  verified byte-identical on this phone and against recmd.py with other
  UUIDs). Pack bundles with `COPYFILE_DISABLE=1`.

### Monitor stayed in standby after a suspend while docked, 2026-11-12

- **What happened:** about 35 s after docking, a power key press made GNOME
  suspend (power-button-action `suspend`). The resume with the dock attached
  went wrong: `qcom-qmp-combo-phy: phy initialization timed-out`, DP link
  training failed once, then `vblank timeout` / `frame done timeout` on the
  DP encoder; the dock's USB3 side was dead. The dock itself stayed wedged:
  replugging the phone and even rebooting it gave the same PHY timeout, only
  power-cycling the dock fixed it. Turning DP off in Mutter while the encoder
  was stalled was followed by a reboot (watchdog, probably).
- **Why the phone got hot (67 C):** the resume also restarted the SLPI. The
  SDSP fastrpc probe moves the reserved region from HLOS to the DSP VMs on
  every probe; after a restart HLOS no longer owns it, SCM refuses (-22), and
  the glink channel is offered again about 3000 times/s (900k log lines,
  hexagonrpcd-sdsp restarted 165 times, sensors dead). Handing the region
  back in remove is refused with -22 as well. Fix:
  `extra-fastrpc-sdsp-once.py` assigns it only once. Tested by loading the
  patched module and stopping/starting the SLPI: no assign failures,
  `/dev/fastrpc-sdsp` comes back. After a mid-session SLPI restart GNOME still
  gets no light values until reboot (separate, not fixed).
- **Avoidance (`nura-dock`):** while docked the power key does nothing (the
  previous action is saved in `~/.local/state/nura-dock/` and restored on
  undock or at the next start); 12 s after docking, if the port runs pin
  assignment D but no SuperSpeed device appeared, it shows "Dock not
  responding: power-cycle the dock".
- **Traps:** `rmmod fastrpc` deadlocks in glink (`device_del` in
  `qcom_glink_destroy_ept`), and a reboot then hangs in `device_shutdown`; get
  out with sysrq `s`, `u`, `b`. To test a new fastrpc.ko, blacklist the module
  in `/etc/modprobe.d`, reboot, insmod, remove the blacklist.
- **Phone panel dark while docked:** removing DSI-1 from the Mutter config
  (external monitor only) hard-hung the phone within seconds (watchdog
  reset, nothing in the journal) and wedged the dock again (no Type-C partner
  at all afterwards, only VBUS). Instead `nura-dock` keeps the panel
  configured and writes `bl_power=4` (udev rule
  `72-nura-dock-backlight.rules` makes it writable for `plugdev`); it
  re-asserts this every 5 s in case GNOME's unblank turns it back on. Second
  stuck-dock check: power on the port (`pm8150b-charger/online`) but no
  `port0-partner` for 15 s. The DSI-disable hang is not investigated yet.

## LG G8x Tweaks package, 2026-11-12

- One apk, `nura-g8x-tweaks`, carries every userspace tweak: settings app
  ("LG G8x Tweaks", libadwaita; GNOME Settings cannot host third-party
  panels), root helper `nura-tweaks-helper` (pkexec, validates, applies),
  `/etc/nura/tweaks.conf`, patched hexagonrpcd 0.5.0 and libssc 0.4.4 under
  `/usr/lib/nura-g8x` (system packages untouched), gyro, touch and pocket
  guard, nura-dock, Wi-Fi sleep hook, camera tuning, GNOME defaults, and the
  SensorDaemon NaN guard (re-applied by an apk trigger when gnome-shell
  changes). Built in an official Alpine edge container, signed with a
  persistent key kept in `out/apk-key/` (never published).
- Traps: postmarketOS applies systemd presets after every install and
  disabled the units that post-install had enabled, so ship
  `system-preset`/`user-preset` files. `default_prepare` applies every
  `*.patch` with -p1 (hexagonrpc patches are -p0: renamed to `.diff`).
  Private libraries outside the search path break abuild's dependency
  tracing (`!tracedeps`, rpath). libcamera-ipa owns
  `/usr/share/libcamera/ipa/softisp/imx363.yaml`: tuning goes to
  `/etc/libcamera/ipa/softisp/` (searched first). apk wants the key file
  named exactly like the signer.
- Tested on the phone after a reboot: all services from the package,
  iio-sensor-proxy maps the packaged libssc, helper validation works.

## Dock lost after a reboot while docked, 2026-11-12 (open)

- Reproducible: rebooting with the dock attached leaves the port without
  PD (no DisplayPort, no charging); the dock then switches its power off
  and only a dock power cycle brings it back. A phone replug does not help
  and the port stops seeing attach/detach until the typec driver is rebound.
- TCPM log at boot: port reset, re-attach at 2.4 s, then 310 ms wait for
  Source_Capabilities, soft reset TX fails (no GoodCRC), hard resets.
  `msg-rx-discarded` counts 16-20: the dock did talk, the PD PHY dropped
  every message. A working attach to a powered dock logs `VBUS on` first,
  then capabilities arrive 85 ms later; at boot there is no `VBUS on` event
  (VBUS was already there before the driver). PD PHY registers
  (0x1740-0x1750) are identical in both states, so it is not a stale RX
  buffer. Next: kernel experiment (PHY reset once VBUS is known present /
  PD RX re-arm on attach), RAM-booted.
- `pm8150b-charger` `online`/`voltage_now` read 0 even with a working
  dock: not usable as a VBUS signal.

### Dock boot PD: clean detach at port start (2026-11-12, experiment A)
- Cause confirmed: when the Type-C port starts with the dock already attached and VBUS on (reboot while docked, or a driver rebind), the dock is still in the old PD contract. TCPM waits for capabilities, the PD PHY gets nothing usable, soft reset TX fails, hard resets follow and the dock switches its power off until it is power-cycled.
- Fix (`pmaports/kernel-src/extra-typec-boot-detach.py`): at port start, if `TYPEC_MISC_STATUS` shows CC attached and VBUS present, turn the Type-C block off (`TYPEC_DISABLE_CMD`) for `qcom_pmic_tcpm.boot_detach_ms` (500 ms). The dock sees a replug and negotiates from scratch.
- Tested from RAM (build #67): Mac attached at boot still worked; driver rebind while docked brought PD, DP alt mode and the monitor back about 1 s after the detach. Control (boot_detach_ms=0) rebind: the test kernel was then reset by the hardware watchdog (pon_reason PBS_WD) and the flashed #66 booted docked and showed the original failure.
- **Flashed 2026-11-12** as build #67 (`out/boot-flash.img`; previous #66 in `out/boot-flash-prev.img`). Real reboot while docked: detach at 1.05 s, PD and DP-1 connected. Kernel package patch regenerated.
- Testing tip: Wi-Fi SSH (`out/probes/g8xw`) works while docked; a driver rebind (`unbind`/`bind` of `c440000.spmi:pmic@2:typec@1500`) reproduces the reboot case without rebooting. `install-boot.sh`'s background reboot did not fire over Wi-Fi: reboot separately.

### Boot log triage (2026-11-12, build #67, docked boot)
Full list: `out/boot-warn.log`. Fixed:
- `Driver 'i2c-qcom-cci' / 'leds-qcom-flash' is already registered`: old `.ko` files on the rootfs for drivers that are now built in, loaded again by udev. Moved to `/var/tmp/stale-ko/` on the phone, `depmod -a`. A fresh kernel package does not ship them.
- `rtl_nic/rtl8153a-3.fw` missing (dock Ethernet): `linux-firmware-rtl_nic` installed and added to `nura-g8x-tweaks` depends (pkgrel 2). Ethernet worked without it; the firmware carries Realtek's fixes.
Harmless or known, left as is:
- Phone discharging while docked: the 75-80% charge limit pauses charging by suspending the charger input (charger reads online 0). Expected between 75 and 80%.
- `phy initialization timed-out` once at 2.66 s: USB3 (5 Gbit/s hub, Ethernet) and DP come up right after. Not the old l18a or pipe-clock bug.
- arm-smmu context faults at DPU init (SID 0xc20/0x800, iova 0x9d8xxxxx): the display engine still scanning out the bootloader splash while the SMMU takes over. One burst, display fine.
- `pclk0 rcg didn't update`: known, pre-existing (see above).
- ramoops `-22` on `dtbo-holder:dtbo-sink:ramoops`: second ramoops node from LG's overlay; `b0000000.ramoops` is the active one.
- `pm8150b-charger: failed to send synthetic uevent: -11`: a property read returns -EAGAIN during the boot uevent replay; twice at boot only.
- `QMI wait timeout` (slim-ngd) and `din-ports mismatch`: the known microphone boot race.
- Wi-Fi `invalid MAC address; choosing random`, ext4 `mounting unchecked fs` on /boot, ath10k `chan info: invalid frequency 0`, Bluetooth `Frame reassembly failed` once, `Kernel image misaligned` (LG bootloader): cosmetic.
- GNOME "Unknown USB mode" notification: `usb-moded-notify` (from postmarketos-usb-moded) runs, but the `usb-moded` daemon is not installed or running, so its D-Bus calls fail. Not fixed yet (user: later).

### Battery hold, charge current/voltage, monitor colors, 4K (2026-11-12, build #68)
- **Flashed 2026-11-12** as build #68 (`out/boot-flash.img`; #67 in `out/boot-flash-prev.img`). Boots, charger online, tweaks applied.
- **Hold instead of cycle** (`extra-smbx-hold.py`): the charge limit paused charging by suspending the USB input, so a docked phone drained about 460 mA from the battery down to the start threshold and charged again (a loop every few hours). Pausing now only clears `CHARGING_ENABLE_CMD`; the input stays on. RAM test: paused at 70 % on the Mac, charger online, battery current under 1 mA. `qcom_smbx.hold_mode=0` brings back the old behaviour.
- New runtime parameters `/sys/module/qcom_smbx/parameters/charge_ma` (100-3000, default 1950) and `float_mv` (3900 up to the 4400 mV design maximum). Tested: 100 mA cap gave about 100 mA, 1950 back to the input limit (Mac port about 300-340 mA). Float voltage writes the register; its effect only shows near full.
- Tweaks: CHARGE_LIMIT (turns on UPower's "Preserve Battery Health" through `EnableChargeThreshold`; UPower re-reads CHARGE_LIMIT only on re-enable, so the helper toggles it), thresholds now any whole percent, CHARGE_HOLD, CHARGE_CURRENT_MA, CHARGE_VOLTAGE_MV.
- **Washed-out monitor colors**: GNOME applies the colord profile built from the monitor's EDID (U32R59x claims slightly wider than sRGB primaries). With the profile inhibited the user saw better colors. nura-dock now holds colord's `ProfilingInhibit` on external monitors while docked (tweak MONITOR_COLOR_PROFILE=0 default). DP output itself is full-range RGB, 10 bpc. msm DP ignores the debugfs `edid_override`, and reading `DP-1/dp_test_active` oopses (NULL in `msm_dp_test_active_show`): never `cat DP-1/*`. Never leave `DP-1/force` set: it kept DP-1 "connected" after undock, so the phone panel stayed dark; reset with `printf unspecified > force` and `echo detect > /sys/class/drm/card1-DP-1/status`.
- **Resolution**: the dock gets pin assignment D (2 DP lanes at HBR2 + USB3): 4K at 30 Hz or 1440p at 60 Hz (nura-dock picks the biggest mode at 50 Hz or more). The TB16 also offers pin C (4 lanes, USB 2 only on the dock), which would carry 4K at 60 Hz; the typec displayport driver picks D on every attach, and writing C to `pin_assignment` only applies on the next mode entry. Not done yet.
- **"Unknown USB mode" notification**: usb-moded-notify asks usb-signaller, which never runs (Nura sets up the USB gadget itself). Disabled through the tweaks package user preset.

### Suspend killed the battery overnight (2026-11-13)
- What happened (user chose Suspend 2026-11-12): 16:21 s2idle, resumed 20:10 (fine). On that resume the SLPI sensor process crashed (`hexagonrpcd: Broken pipe`, `PDM: sensor_process crash`), the SLPI restarted and fastrpc then failed every probe with -22 (`Assign memory protection call failed`), about 3000 times a second, with no `/dev/fastrpc-sdsp`. A later suspend entry at 22:07 reset the phone (pon PS_HOLD). It came back awake, auto-suspend is off for server use, so it ran 7 h 42 min until UPower powered it off at the low-battery limit.
- **Why the fastrpc fix was not active:** `/lib/modules/7.0.0-sm8150/updates/` holds the whole #66 module set, installed flat, and `updates/` wins over `kernel/` (`modinfo -n fastrpc`). The sdsp-assign-once module was only ever insmod-tested. Installed the #68 fastrpc into `updates/` (old copies in `/var/lib/nura-mods-prev-68/`). After that, an SLPI stop/start brings `/dev/fastrpc-sdsp` back with 0 assign failures. **Always check `modinfo -n` after installing a module.** Check a loaded module with `grep <static symbol> /proc/kallsyms`.
- `unit/suspend/nura-sensors-sleep` (systemd-sleep hook, in the tweaks package) stops iio-sensor-proxy and hexagonrpcd-sdsp before suspend and starts them after, so the DSP session is closed cleanly.
- Test without logind (sshd holds a block inhibitor): `out/probes/suspcycle.sh N SECS` runs `/usr/lib/systemd/systemd-sleep suspend` (hooks included) with an RTC alarm. 3 x 90 s cycles: all resumed, sensors up.
- Drain: about 3.4 %/h during the 3.8 h s2idle (73 % -> 48 % over 6 h incl. about 2 h awake at about 6 %/h). aosd/cxsd stay 0: no SoC-wide sleep (see the deep sleep passes above).

### Deep sleep, fourth pass (2026-11-13)
- **Standby run 2026-11-13** (logs in `out/logs/`): unplugging the cable woke
  the phone from s2idle after 4 min (a Type-C change is a wake source), then
  GNOME never suspended again (`sleep-inactive-battery-type` = nothing). Awake
  with the screen off it drained 28 % -> 15 % in 3 h 18 min (3.9 %/h), about the
  same as s2idle (3.4 %/h): suspend saves almost nothing while aosd/cxsd/ddr
  stay 0. Wi-Fi uses a random MAC, so the DHCP address changes (.119/.120/.121);
  `out/probes/g8xw` now uses `g8x.local`.
- **CCI leaked every camera clock on each system resume** (mainline bug,
  `kernel-src/extra-cci-pm-leak.py`): `cci_suspend()` only disables clocks if
  the device is runtime-active, `cci_resume()` always enables them. The CCI is
  normally runtime-suspended, so every suspend/resume added one reference to
  camnoc_axi, slow_ahb, cpas_ahb, cci and the MCLKs in the node: camcc, MMCX
  and the crystal stayed on for the rest of the boot. Measured +1 per suspend
  (+2 on the shared camnoc_axi). Fix: `pm_runtime_force_suspend/resume`.
  Verified on a RAM test: all camera clocks stay 0 across suspends. Upstream
  candidate. `cci_remove()` leaks one more reference (autosuspend cancelled by
  `pm_runtime_disable` while active); only matters on unbind.
- **Compute NoC can drop its boot vote** with the BCM keepalive on CO0/CO1
  (`out/probes/extra-icc-sm8150-sync.py.disabled` minus sync_state, staged as
  `kernel-src/extra-zz-icc-keepalive.py` with the reset knob for tests only):
  all 10 providers released, phone alive, cDSP/ADSP/SLPI/modem running.
- With votes released, USB unbound over Wi-Fi, the camera fix, and WCD934x +
  hci_uart blacklisted (`EXTRA=" modprobe.blacklist=..."` for build-dtb.py),
  `ln_bb_clk2` and the BT UART clock were 0, bi_tcxo 9. A 180 s RTC suspend
  then **hung the phone**: no ping on USB or Wi-Fi, gadget still enumerated,
  no watchdog reset. Likely the "UFS stall" seen before with released votes
  (device->DDR paths) once the SoC really entered a deeper state. Next time:
  shorter suspend with USB bound first, and ask before off-USB suspends.
- Remote processors release their XO proxy votes (handover IRQs fire).
- **Don't run systemd-sleep from an SSH shell**: it freezes user.slice,
  including itself, and never suspends. Run it with `systemd-run`.
- **Hang bisect (2026-11-14, 60 s RTC suspends, USB unbound over Wi-Fi,
  `out/probes/offusb.sh`):** camera fix only: wakes, counters 0. Plus all
  interconnect boot votes released: wakes, counters 0. Plus WCD934x and
  hci_uart blacklisted (`ln_bb_clk2` and BT UART clock off): **hangs again**,
  reproducibly, no ping, needs a side-key reset. So the hang appears only once
  the last apps-side crystal holders are gone, i.e. when the SoC can
  actually try XO shutdown / AOSS sleep: entering deep sleep may work and
  resuming from it fails (wake path: PDC/RTC, AOSS QMP, DDR). Next: split
  WCD934x vs hci_uart, then look at resume (ramoops/pstore after the reset).
- **Split (2026-11-14):** codec only blacklisted (`ln_bb_clk2` 0, BT UART on):
  wakes. hci_uart only blacklisted (BT UART 0, `ln_bb_clk2` on): wakes.
  Both off: hangs. Neither driver is the cause; the hang needs *no*
  apps-side crystal holder left, so it is the SoC's first real XO-shutdown
  attempt failing to resume (or entering it badly). Look at the wake path
  next (PDC/RTC wake IRQ in XO shutdown, AOSS, DDR self-refresh, the
  power-fragment sleep-set votes). Recover a hang with Google Assistant key +
  Volume down.

### Deep sleep works (2026-11-14, RAM tests, not flashed)
First full SoC sleep on mainline: a 60 s RTC suspend with Wi-Fi, Bluetooth,
the sound card, PipeWire and a prior mic capture gave aosd/cxsd/ddr = 1, about
56 s asleep. Fixes, each found by measurement:
- **PMIC wake was not routed through the PDC** (`power-fragment.dtsi`
  `&spmi_bus`): sm8150.dtsi uses GIC SPI 481, sm8250 uses `<&pdc 1>`. In XO
  shutdown only PDC interrupts wake the SoC, so the RTC alarm never woke the
  phone: the earlier "hangs" (needed Assistant + Volume down) were the first
  real deep sleeps, never waking.
- **qcom_geni_serial kept an open UART's clocks in suspend**
  (`extra-geni-serial-sleep.py`): `uart_suspend_port()` powers off through
  `pm_runtime_put_sync()`, which the PM core blocks during system suspend.
  The BT UART (hci_qca keeps it open) held GPLL0/XO. Fix: force runtime
  suspend/resume around the serial core. Verified with a clk trace.
- **WCD934x MCLK** (`extra-wcd934x-sleep.py`): our mic-race fix plus the SWR
  master held `ln_bb_clk2` forever. Device system-sleep ops now drop every
  MCLK reference (regmap cache-only) and restore it plus `regcache_sync` on
  resume. Component suspend is never called: the sm8150 card has no
  `snd_soc_pm_ops`.
- **Sound routing loop** (`audio-fragment.dtsi`): `audio-routing` had
  ("MultiMedia1 Playback", "L/R SPK"), i.e. speaker output feeding the FE DAI.
  DAPM kept MM1 -> SEC_MI2S -> both CS35L41 (boost on) powered with no
  stream: AFE port running, ADSP never idle, amps burning power. Removed.
- **SLIMbus NGD suspended mid-stream** (`extra-slim-stream-pm.py`): the core
  only held runtime PM per message, so the NGD sent the ADSP "SLIMbus
  inactive" ~100 ms into every capture and nothing after it ended. Now the
  stream holds a reference from enable to disable.
- **NGD never removed channels** (`extra-slim-ngd-disable.py`): no
  `.disable_stream`, and the core's remove/reconfigure messages (0x40-0x5f)
  are dropped by the NGD xfer. After the first capture the ADSP kept the
  SLIMbus channel active and never slept (100 % -> 0 % asleep after one 2 s
  arecord). New disable_stream sends `SLIM_USR_MC_CHAN_CTRL`
  [SLIM_CH_REMOVE(2)<<6 | laddr, tid, ch...] + `RECONFIG_NOW`, as in the
  downstream slim-msm-ngd.c (LineageOS oneplus sm8150). After: ADSP 100 %
  asleep after repeated captures, recordings non-silent.
- Interconnect boot votes are still released with the debug knob in these
  tests (compute NoC needs the CO0/CO1 keepalive).
- Test helpers: `out/probes/offusb.sh` (USB unbound over Wi-Fi, 60 s RTC
  suspend, hang detection), `clktrace.sh`, `kpsusp.sh`; `build-dtb.py
  EXTRA=` appends to the command line (blacklist a module, insmod the test
  build from /var/tmp; never install it).
- **Real interconnect sync_state** (`extra-icc-sm8150-sync.py`, now in
  kernel-src; debug knob removed from the tree): with the power fragment and
  the CO0/CO1 keepalive, every boot vote is released at boot, all DSPs run,
  UFS stress (3 x 400 MB write+read with idle gaps) clean. The earlier "UFS
  stall" did not come back.
- **GPU had no DDR vote** once the boot votes went: the A640 GMU bandwidth
  table is a single "off" level, sm8150.dtsi has no GPU interconnect, glmark2
  fell 534 -> 238. power-fragment adds `gfx-mem` and `opp-peak-kBps` per GPU
  OPP (a6xx votes through dev_pm_opp_set_opp, NULL on GPU suspend): 528.
- **Light sensor silent after the last client goes away** (on #68 too, not
  deep sleep): libssc enables light as an *on-change* stream. LG's driver
  sends a first sample only on the first enable after boot. While
  iio-sensor-proxy holds it, extra ssccli clients work any number of times;
  once the last client disables it (proxy stop, suspend), every later enable
  is silent in a dark room. Varying panel brightness gave one sample once,
  then nothing. Not verified whether a real ambient change wakes it (needs
  a person and a lamp). Test: WARN instead of FAIL after a proxy restart.
  Tried 2026-11-14: a SEE flush request (msg 2) right after the on-change
  enable is accepted and answered, but no light sample comes back. Next
  ideas: keep a permanent client across suspend (stop the hook restarting
  iio-sensor-proxy), find LG's display-state input to the ALS.
- Boot race seen once in 5 boots of #77: the NGD never got "master
  capability" (QMI wait timeout, no sound card). Same family as the known
  microphone boot race; a reboot fixes it.
- Tweaks r4: Standby group with AUTO_SUSPEND_MIN (0 = never, default; applied
  by the app through gsettings and `nura-tweaks-user.service` at login) and
  WIFI_STABLE_MAC (NetworkManager `wifi.cloned-mac-address=stable`).
- Unplugging the cable still wakes the phone (VBUS change is a PMIC wake
  source, now routed through the PDC); Android behaves the same.
- **Final image #77** (`out/boot-flash-new.img`, TEST=0): RAM-tested, 53 PASS
  0 FAIL, glmark2 528, three 60 s off-USB suspends with audio/BT/PipeWire/
  Wi-Fi up all reached aosd/cxsd/ddr (~57 s each). New
  slim_qcom_ngd_ctrl and snd_soc_wcd934x installed in updates/ and kernel/
  (old ones in /var/lib/nura-mods-prev-77/). Tests: libssc path updated to
  the package location.
- **No sound on 1 boot in 5 (fixed, `extra-slim-ngd-qmi-wait.py`):**
  `qcom_slim_ngd_up_worker()` waited only 1 s for the ADSP's SLIMbus QMI
  service and never retried, so a late service meant no SLIMbus, no WCD934x,
  no sound card for that boot. Now 15 s. 5 of 5 boots good after installing
  the module (old one in /var/lib/nura-mods-prev-78/). The one "QMI wait
  timeout" left per boot is a second, redundant worker run.
- **Possible boot hang from nura-firmware-loader (2026-11-14, unconfirmed):**
  after installing tweaks r7, which enabled the loader on the flashed phone
  (unit then ran before udev with `DefaultDependencies=no` and called
  `qbootctl` with no timeout), the next boot never reached the network (USB
  gadget enumerated, no DHCP, no Wi-Fi) for over 10 min. A dry run into a
  temp root had been fine, but the early-boot ordering was never RAM-tested.
  Fix in r8: normal dependencies after udev trigger, 60 s timeout, timeouts on
  qbootctl and mount, WantedBy multi-user. Recovery: `out/boot-recovery.img`
  (cmdline `systemd.mask=nura-firmware-loader.service`) and
  `out/probes/recover-watch.sh`. Lesson: RAM-test any new early-boot unit.

## Boot hang and dead sensors from the early firmware loader (2026-11-14)

- The r7 `nura-firmware-loader` ran in early boot (`DefaultDependencies=no`,
  `WantedBy=sysinit.target`) as a oneshot with no start timeout. It blocked
  the boot forever. Slot b was already marked successful, so the bootloader
  never fell back. Recovery: hold Volume Down through the restart until
  fastboot appears, `fastboot boot` an image with
  `systemd.mask=nura-firmware-loader.service`, delete the
  `sysinit.target.wants` link, install r8. Rule: never enable an early-boot
  unit that was not first run by hand on a RAM-booted image.
- The same run seeded the sensor registry with `cp -a`, which kept LG's
  uid 1000 and mode 0600. hexagonrpcd runs as `fastrpc` and could not read
  the registry, so the SDSP started no sensors: no auto-brightness, no
  rotation, no proximity. Fix (r9): plain `cp`, then
  `chown -R fastrpc:fastrpc`; post-install/upgrade repairs existing installs.
  Restarting hexagonrpcd-sdsp mid-boot does not re-attach the sensors; a
  reboot is needed.
- A stale hand-copied `slim-qcom-ngd-ctrl.ko` in
  `/lib/modules/*/updates/` (no owning package) overrode the packaged #77
  driver; the QMI wait timed out and the sound card never appeared. Check
  with `apk info -W $(modinfo -n <mod>)`; never leave test modules in
  `updates/`.

## Standby drain, first measurement (2026-11-14, build #77, tweaks r9)

- Awake on battery, screen off, Wi-Fi up: ~90-125 mA (~0.4-0.5 W),
  ~2.7 %/h (91 -> 85 % in 2 h 15 min).
- Suspended in 30 min RTC cycles (devtools/power/drain-logger.sh): cxsd
  counted 1797 s of every 1800 s cycle (~100 % SoC deep sleep), but the
  gauge fell 85 -> 82 % in 2.5 h (~1.2 %/h, ~45 mA). With 1 % gauge steps
  this is rough, yet far above the few mA a collapsed SoC should draw: some
  rail/peripheral outside the SoC (display, touch, sensors, modem, Wi-Fi
  chip) stays powered. Next: per-rail check (regulator summary in suspend,
  modem off, Wi-Fi off) and a longer run.
- The 6th 30-minute suspend never resumed: the RTC alarm 30 min later
  ended in a reset (`pon_reason=ON:HR,OFF:PS_HOLD(PBS_WD)`), i.e. the
  PMIC watchdog fired when the SoC failed to come back. 20 s suspends and
  the first five 30-minute ones were fine. Open: no pstore/ramoops to see
  the resume path; enable ramoops next.
- Found drain source 1 (2026-11-14): our own `lc898123` OIS/AF driver kept
  `cam_rear_n_afvdd` (2.8 V) on with the lens servo running from boot,
  including in suspend. Fixed: powered only while the lens subdev is open,
  always off in system sleep. Tested on RAM boot `out/boot-lctest.img`
  (`modprobe.blacklist=lc898123`, module insmod'ed from /tmp): rail off when
  idle, camera group 4/4 pass. Not in a package yet.
- ramoops@b0000000 exists and registers, but was empty after the
  PS_HOLD/PBS watchdog reset: a PMIC reset loses it, or the SoC never ran
  again. Test boots carry `panic=10 softlockup_panic=1 hung_task_panic=1`
  so a kernel-side hang becomes a warm reset that keeps the log.
- WCN3990 WoWLAN: disconnect, magic packet, 22 patterns, net-detect. It is
  disabled now, so Wi-Fi drops in every suspend (no Android-like push).
- Lens power v2 (build #78, flashed): wireplumber's libcamera monitor keeps
  every camera subdev open, so open/close-based power never turned the lens
  off. The lens now follows the IMX363 analog rail (`sensor-supply =
  <&cam_rn_avdd>` in the DT): a regulator notifier powers it up when the
  sensor starts (restoring the last focus value), a 2 s check powers it off
  once the rail is off, system sleep always powers it off. Checked: rail on
  while `cam -c 3` streams at 30 fps, off a few seconds later; suite 56 pass.
- `/lib/modules/*/updates/` holds the real (Nov 12) module set and
  overrides `kernel/`, which is an older, incomplete copy (no camera
  sensors, no v4l2-cci, sleep blockers back). Moving `updates/` away broke
  cameras and deep sleep; it was restored. Replace single modules there,
  with a backup; the kernel package should own one clean tree (open item).
- Wake-on-Wi-Fi: WCN3990 supports WoWLAN, but `nura-wifi-sleep` rfkills
  Wi-Fi before every suspend because ath10k_snoc crashed the phone when
  suspending with Wi-Fi up. Android-like standby needs that crash fixed
  first; every attempt can hang the phone, so do it with the user present.
  Unicast-only patterns are not enough: ARP requests are broadcast (add an
  ARP-for-our-IP pattern).
- A USB host that is talking to the gadget aborts s2idle immediately
  (`dwc3-qcom-legacy: port-1 HS-PHY not in L2`). Suspend tests on USB must
  detach the gadget first (`out/probes/wowtest.sh`).

## Wi-Fi in standby (Android-like), 2026-11-14 (work in progress)

- **ath10k rx path died after a WoWLAN wake** (`failed to extract amsdu:
  -11`, then every later rx indication dropped, link "up" but deaf, beacon
  loss minutes later). The frame that matched the wake pattern arrives with
  an rx descriptor lacking LAST_MSDU; `ath10k_htt_rx_in_ord_ind()` then sets
  `htt->rx_confused` for good. Fix `extra-ath10k-wow-rx.py`: drop that one
  A-MSDU. After it: 12/12 pattern wakes recovered, link always up. RAM-tested
  with `modprobe.blacklist=ath10k_snoc` + insmod from /tmp, then installed in
  `/lib/modules/*/updates/` (backup `/var/lib/nura-modbak/`).
- **Suspend with Wi-Fi up works with WoWLAN armed** (`iw phy phy0 wowlan
  enable disconnect patterns ...`): the SoC reached aosd/cxsd/ddr sleep
  (23 s of 26 s in one run). Without a WoWLAN config mac80211 shuts the chip
  down in suspend. `iw ... wowlan enable any` fails (-EINVAL) on ath10k.
- **NetworkManager tears Wi-Fi down on suspend** (logind PrepareForSleep) unless
  `wifi.wake-on-wlan` is set and WoWLAN is currently enabled on the phy.
  `unit/standby/90-nura-wifi-standby.conf` sets it (4 = disconnect); the hook's
  post step must leave WoWLAN enabled (disabling it made every second suspend
  drop the link).
- **Pattern choice matters on a real LAN.** Single-pattern bisect (sensors
  stopped, Mac idle, 25 s suspends): only "any IPv4 TCP to the phone" woke it
  early; IPv6 TCP, unicast/broadcast ARP, NS multicast and no-pattern slept
  26-29 s. Something on the home LAN sends stray TCP to the phone's address.
  Default is now TCP data (PSH+ACK, flags byte 47/67) on connections the
  phone opened + ARP; mode 2 adds SYN, mode 3 UDP/ping/ICMPv6.
- **Test pitfalls:** open SSH sessions hold block inhibitors (stale
  waiters from earlier loops made `systemctl suspend` fail with "Operation
  denied due to active block inhibitor", looking like 0 s sleeps);
  `systemctl suspend` returns before the sleep, so wall-clock around it
  lies; rtcwake direct (no hooks) leaves the SLPI sensor DSP waking the
  phone every ~22 s (`2400000.remoteproc` wakeup source) - stop
  nura-gyro/iio-sensor-proxy/hexagonrpcd first; a talking USB host aborts
  s2idle (`HS-PHY not in L2`), detach the gadget.
- **Modem watchdog crash in suspend (hang).** The previous boot's journal
  ended with `remoteproc1: crash detected in modem: type watchdog` 3.5 s into
  a suspend, `ipa: GSI command timed out ... error -5 resuming channel`, then
  nothing: the phone hung until the apps watchdog reset it (PS_HOLD). Same
  signature as the unexplained 30 min suspend failure of the drain run. About
  1 in 55 suspends. Standby stays off by default (STANDBY_DELAY_S=0) until
  the rate is known with/without Wi-Fi (loops A/B, `out/probes/suspendloop.sh`).

### Wi-Fi standby results (2026-11-14, tweaks r11, kernel r5)
- Suspend loop, WIFI_STANDBY=1: 50 of 50 suspends of 10 s passed, 0 modem watchdog crashes, Wi-Fi stayed
  connected (one Not connected reading, recovered). About 1 in 5 suspends ended early by a pattern wake (LAN noise).
- Push test with the PSH+ACK patterns: Mac pushed a TCP line to the sleeping phone after 25 s; wake reason
  WOW_REASON_PATTERN_MATCH_FOUND, the phone acked 3.8 s after the push. The ath10k rx fix is now in the kernel patch (r5).
- The single earlier modem crash (about 1 in 55) was not reproduced in 50 suspends, so it stays a low-rate risk.
- Package pitfall: the postmarketOS preset trigger disables new units unless they are in
  /usr/lib/systemd/system-preset/80-nura-g8x.preset. nura-standby.service is listed there now.
- Not yet tested: the screen-off suspend daemon (needs USB unplugged, usb0 carrier blocks it), drain with Wi-Fi up.

### Waydroid works (2026-11-15)
- First attempt hung the phone (journal lost, PMIC watchdog reset after ~15 min). Second attempt, with `dmesg -w` streamed to the Mac,
  did not hang: container (`systemctl start waydroid-container`) then `systemd-run --user --unit=wd-session -E WAYLAND_DISPLAY=wayland-0
  waydroid session start`. Android 13 (Lineage 20) reports sys.boot_completed=1 in about 60 s; SurfaceFlinger runs GLES on freedreno FD640
  (host Mesa), gralloc minigbm_gbm_mesa. Binder works with BINDERFS off.
- Pitfalls: a session started from an ssh shell (nohup) dies when the shell exits; run it as a systemd user unit. `waydroid shell`
  needs root. The cause of the first hang is unknown (suspect: session started while the first container start was racing the
  desktop session); it did not repeat. waydroid-container stays disabled at boot until the UI is verified on screen.

### Waydroid network and camera (2026-11-15)
- No internet in Android: the postmarketOS nftables `inet filter` chains (input policy drop, forward policy drop) block the waydroid0
  bridge even though waydroid adds its own accept rules (a drop in any table wins). Fix: /etc/nftables.d/52_waydroid.nft (in tweaks r12).
  The container only gets its DHCP lease after a container restart once the rules are loaded.
- Camera: Android uses ro.hardware.camera=v4l2 (vendor camera provider ext), which needs a plain V4L2 capture node. Our cameras are
  CAMSS/libcamera (media-controller, no usable /dev/video capture node), so the Android camera app sees nothing. Not fixed.
  Option: a v4l2loopback device fed by libcamera/PipeWire and passed into the container (needs the v4l2loopback module).
- CI speed: the kernel compile is 54 of 60 minutes. Workflow now caches ccache/distfiles/apk downloads and builds the kernel via
  `CC="ccache clang"` (linux r6); the first run after this fills the cache, later runs should skip most of the compile.
- Waydroid hang #2 (2026-11-15 23:19): the previous boot's journal shows no kernel oops or panic. It ends with power-button and
  screen-on events from gnome-shell, then 161 `clutter_press_gesture_get_pressed: assertion CLUTTER_IS_PRESS_GESTURE` lines in 8 s
  (touch on the Waydroid window), then the phone was restarted (by the user). So the freeze may be the GNOME shell/Mutter touch
  gesture code, not the kernel. Hang #1 left no trace at all. Waydroid stays off at boot; retest the UI with a keyboard/mouse-free
  check (screenshots over ssh) before touching the window.

### Getting into fastboot from Linux, and the Egistec trustlet (2026-11-15)
- `systemctl reboot --reboot-argument=bootloader` hangs in userspace shutdown and ends in a normal boot. The raw syscall
  `reboot(RESTART2, "bootloader")` (devtools/bootloader-reboot.py, run as root) reaches fastboot in about 8 s, every time.
  ramtest.sh should use it. Details of the trustlet loading: plans/fingerprint.md.
- Do not RAM-boot the CI `nura-lg-mh2lm-boot.img` on the phone's existing system: its initramfs expects the CI userdata layout, stays in
  the first boot stage (USB serial "postmarketOS", no network) and, with no test watchdog, only the PMIC watchdog resets it (about
  10 min). CI boot images are verified together with the CI userdata image (flash both), or by checksums only.

## Rebase to 7.4-rc1 (2026-11-15)

Tooling: `devtools/rebase/rebase.sh REF NAME` (inside nura-kbd) applies every `pmaports/kernel-src` script to a fresh copy of the base and reports OK/FAIL per script; `devtools/rebase/dtb.py` builds the DTB for that tree. Run ONE rebase at a time (two overlapping runs wrecked the tree) and never wipe the tree between a fix and a build you want incremental.

- Base: use `sm8150/7.4-rc1-wip`. `sm8150/7.4-rc1-clean` drops downstream drivers (`qcom_fg.c`, `sound/soc/qcom/sm8150.c`).
- Scripts need `.config` in the tree (rebase.sh copies the shipped config). Never copy files from another release over the tree (`extra-camss-sm8150.py` did; it silently reverted camss to 7.0 and broke the build).
- Already upstream in 7.4, scripts moved to `kernel-src/retired/`: cci-pm-leak, geni-serial-sleep, ufs-lane-clk, slim-ngd-disable, rpmhpd-mmcx-noret (rpmhpd now skips retention for all domains), qmp pipe clk in com_init (only the error-path fix remains).
- API changes: v4l2 `set_fmt/get_selection/set_selection` pad ops got a `const struct v4l2_subdev_client_info *ci` argument (`get_fmt` did not); PAS calls moved from `qcom_scm_pas_*` to `qcom_pas_*` (`linux/firmware/qcom/qcom_pas.h`); `v4l2_fh_add/del` take the file.
- Old config options changed type (IPV6, NETFILTER_NETLINK, MULTIPLEXER warnings from olddefconfig): check them.
- Kernel release now contains the git hash (`7.4.0-rc1-sm8150-g...-dirty`): set LOCALVERSION for packaging, modules install into a dir of that name.
- OrbStack's Docker engine hangs under long `docker exec` pipes; run long jobs with `docker exec -d` and poll a log file.
- RAM boot of every 7.3/7.4 image (patched, unpatched, wip, clean, mainline v7.3.4) hangs before USB/display; unpatched pmOS 7.0 boots with the same config. A kernel regression between 7.0 and 7.3 is the cause; see plans/kernel-rebase.md for the bisect plan. Binder is Rust-only from 7.4 (Waydroid).

## First CI release image on the phone (2026-11-15)

- **Wi-Fi crashed the modem in a loop and hung the phone.** Log: `PDM:
  service 'wlan_process' crash ... MAXIMUM POLL COUNT REACHED FOR
  WCSS_WLAN1_GDSCR.PWR_ON`, then `CCPM: SRPLL lock failed`, and ath10k
  `firmware crashed` with `board_file api 2`. Cause: ath10k always prefers
  `board-2.bin`. linux-firmware's copy has no entry for this phone
  (`qmi-board-id=ff,qmi-chip-id=30224`), so it falls back to the generic
  `bus=snoc,qmi-board-id=ff` entry (SDM845 reference board data), and LG's
  `bdwlan.bin` (`board.bin`, API 1) is never read. The wrong board data stops
  the WCN3990 PLL from locking. The dev rootfs never hit this.
  Fix: `nura-firmware-loader` builds `/lib/firmware/updates/ath10k/WCN3990/hw1.0/board-2.bin`
  (`nura-ath10k-board2`) holding only LG's data under the exact name; the
  kernel searches `updates/` first. The loader runs before `rmtfs`, and the
  modem cannot start Wi-Fi without `rmtfs`, so the file always exists in time.
  Check: dmesg shows `firmware ver ... api 5` and `wlan0` appears.
- **No watchdog on the release image.** The dev rootfs had a hand-made
  `/etc/systemd/system.conf.d/50-watchdog.conf`; the CI image did not, so
  the modem crash loop left the phone hung until a manual key reset. The
  tweaks package now ships `/usr/lib/systemd/system.conf.d/50-nura-watchdog.conf`
  (30 s, `qcom_wdt`). Anything the dev rootfs got by hand must be in a package.
- **`aplay -l` saying "no soundcards" over ssh is a permission issue**, not
  missing audio: the ssh user has no seat ACL on `/dev/snd`. Use `sudo aplay -l`.
- **The LG bootloader has no `fastboot --set-active`** (unknown command).
  Flash the boot image to the active slot (`fastboot getvar current-slot`);
  `devtools/flash-release.sh` does this.
- Release image fixes from the first flash: tweaks-apply failed without
  `/etc/udev/rules.d` and the firmware loader was not enabled (r13).
- Never `modprobe -r ath10k_snoc` to retest: the unload hung the phone.
  Write chained test commands with `&&` (or `set -e`) throughout: a `;` after a
  failed step loaded the driver with the bad board file anyway.

- **CI never cached anything**: the cache paths were `../pmb-work/...`, which
  `actions/cache` rejects ("Relative pathing '..' is not allowed", easy to
  miss: the post step still passes). Every run rebuilt the kernel (53 of 61
  minutes). The work dir is now `/home/runner/pmb-work`; check
  `gh api repos/OWNER/REPO/actions/caches` shows entries after a run.
- **Device package shipped no UCM, accel rule, haptics rule** (the packaging
  TODO from BRINGUP.md was never done, the dev rootfs had them copied by
  hand): GNOME showed "Dummy Output" and the screen was 180 degrees off.
  `device-lg-mh2lm` r4 installs them; `nura-g8x-tweaks` r15 installs the
  GNOME Shell GPU drop-in (`FD_MESA_DEBUG=nogmem`). Audit method: list every
  repo file under unit/ and the device dir and grep the APKBUILDs for its
  name; then diff a fresh image against the dev rootfs.
- Test helpers `out/probes/g8x`/`rs` and `tests/run.sh` take `G8X_USER=user
  G8X_NOPASS=1` for the release image (key login, passwordless test sudo).
- A phone reboot with `pon_reason=...OFF:PS_HOLD` is a software reset, for
  example the Assistant + Volume Down restart combo, not a crash.
- **Full suite on the release image (2026-11-15)**: audio (UCM), Bluetooth,
  Wi-Fi scan, sensors, GPU, display, suspend all pass. Failures that were
  test or image gaps, not driver bugs: the suite hard-coded the `nura` user
  (now detected), needed tools missing from the image (`i2cget`, `cam`,
  `v4l2-ctl`, `evtest`, `iw`; now in the CI `extra_packages`), RDP is opt-in
  (now a WARN), and Wi-Fi / deep_sleep need a connected network (join one in
  GNOME once). "Dummy Output" in GNOME = PulseAudio without the UCM profile
  (this image runs PulseAudio, not PipeWire audio: `51-pulseaudio.conf`
  disables WirePlumber's audio).
- **Autologin**: pmbootstrap's GNOME Mobile image boots to the GDM greeter.
  Many things (PulseAudio, camera, RDP, the sleep tests) only exist inside a
  session, so the dev rootfs had GDM autologin set by hand. It is now the
  `AUTOLOGIN` tweak (default on, "Login" in LG G8x Tweaks).
- **Restored CI cache failed the build** ("ccache: Permission denied"):
  `actions/cache` restores files owned by the runner user, pmbootstrap
  builds as uid 12345 in its chroot. The workflow chowns the ccache and
  distfiles dirs to 12345 after the restore and back to the runner before the
  save (the "ccache statistics" step). First fixed run: 2.2 GB cache saved.
- **Charge limit was not applied at boot** (found 2026-11-15 on the first
  release image: thresholds 100/95 after boot): `nura-tweaks-helper apply`
  only wrote the udev rule and called UPower's `EnableChargeThreshold` when a
  setting *changed*, never at boot. A fresh flash or reboot ran with no limit.
  Boot apply now reloads udev, restarts UPower and enables the threshold.
  Defaults for this phone: 50-60 %, hold at the limit (run from USB, battery
  idle, no trickle loops), 1000 mA, 4200 mV (float voltage; about 85 %
  capacity, much longer battery life). All changeable in LG G8x Tweaks.
- **Charge limit still off after boot even with the boot apply (found on the
  flashed CI image)**: `nura-tweaks-apply.service` has `Before=upower.service`;
  my first fix called `systemctl start upower` from inside it and deadlocked
  (start job waits for the apply job, the apply waits for UPower; D-Bus
  activation also waits). The boot step now lives in `nura-charge-limit.service`
  (After=upower), which restarts UPower so it re-reads the udev rule and
  retries `EnableChargeThreshold` until `ChargeThresholdEnabled` is true.
  Never start a unit from a service that is ordered Before it.
- **First boot after a flash left sensors and audio dead** (user report): the
  remote processors start before `nura-firmware-loader` has copied their
  firmware, so they stay offline until the next boot (known, was "reboot once"
  in the README). The loader now reboots once by itself when it copied
  something and `/var/lib/nura-firmware-reboot` does not exist yet (marker
  prevents any loop). Tested both ways on the phone (nothing missing: no
  reboot; one file removed: copy, then reboot).

### Dock monitor black on the CI release image, 2026-11-15 (fixed by a reboot)
- Release image r6 (kernel, device r5, tweaks r20) with the Dell TB16 dock and Samsung U32R59x: monitor stayed black after hotplug (link trained at HBR2 x2, EDID read, GNOME frames accepted, planes bound correctly). Docking after the first-boot flow does not recover by itself; replugging and power-cycling the dock did not help either.
- During debugging, reading `dp_test_active` in debugfs oopsed the kernel (known upstream NULL deref) and every DP AUX read then timed out (-110). A clean reboot with the dock attached gave a working picture: after a monitor stays black, reboot with the dock attached before digging into registers.
- GNOME also blanked every output (PowerSaveMode 3) after nura-dock turned the panel off; waking it was needed but not sufficient.
- Never read `dp_test_active`/`dp_test_data` from debugfs.

## Dock Ethernet flaps at gigabit, 2026-11-16
- Release image, Dell TB16 RTL8153 (r8152, `Dell TB16 Dock, disable RX aggregation`): carrier toggles on/off about every second while 1000baseT/Full is advertised; no DHCP. Not NetworkManager (same unmanaged), not rtl_nic firmware (moved away, same), not the ECM config (no netdev). With 1000 not advertised the link came up and held at 100 Mbit/s with ping working. It worked at 1 Gbit/s on the dev build (LESSONS "USB-C dock"), so a difference between that kernel/image and the CI one is still open; the cable and switch port were not changed.
- New test group `dock` in `tests/phone/hwtest.py` (`--only dock`, SKIP when undocked); `dock_ethernet` fails on a carrier flap and warns under 1000 Mbit/s.
- 4K60 with `DOCK_4K60=1`: pin C selected, but the dock still reports 2 lanes in DPCD and USB peripherals die; left off. The alt mode enters before the tweak is applied at boot, so the setting would not apply at boot anyway.
- Never flash a boot.img whose pmos UUIDs differ from the installed userdata (initramfs stuck); use `devtools/flash-boot-safe.sh`.
- Ethernet follow-up 2026-11-16: with all modes advertised the link does not come up at all (partner offers 10/100/1000), at 100 it held briefly, at 10 Mbit/s it works; USB3 LPM off on the hub ports changed nothing; the rtl_nic firmware is .zst and not loaded on either build. This pattern is a bad pair in the cable or switch port, not software; try another cable/port before more debugging. `nura-eth-fallback` (tweaks r22) limits a USB NIC to 100 Mbit/s after 3 carrier drops in 12 s.

## Dock gigabit Ethernet fixed: Realtek rtl8153a-3 patch, 2026-11-16
- Cause: `linux-firmware-rtl_nic` (tweaks depends since r2) makes r8152 load the `rtl8153a-3` PHY patch into the Dell TB16's RTL8153 (`ethtool -i eth0` shows `firmware-version: rtl8153a-3 v2 02/07/20`). With it, gigabit autonegotiation completes (partner 1000F in STAT1000) but the 1000BASE-T link never comes up; the switch then downshifts and the link flaps about once a second at 100 too. The dev build had no rtl_nic firmware, hence 1 Gbit/s there. The cable was never the problem (my earlier "bad pair" guess was wrong).
- The patch lives in the chip's RAM and the dock powers the chip: replugging the phone, reloading r8152, disabling the hub port and even using a different r8152 build changed nothing. Only a dock power cycle (adapter out 10 s) clears it.
- Fix (tweaks r23): `/usr/lib/firmware/updates/rtl_nic/rtl8153a-3.fw` is a text file. The firmware loader tries uncompressed names first and `updates/` before the main dir, so r8152 gets this file, logs `checksum fail`, skips the patch. Result: 1000 Mbit/s full duplex, no carrier drops, 427 Mbit/s TCP to a Mac on Wi-Fi.
- Debug aid: `SIOCGMIIREG` on eth0 (scratch `mii.py`; `mii_ioctl_data.val_out` is at ifreq offset 22). CTRL1000 0x0200 + STAT1000 0x3800 = gigabit resolved; STAT1000 0 with LPA lacking bit 15 = partner gave up on gigabit.
- `nura-eth-fallback` (r22) removed again: it hid the bug. `dock_ethernet` now also fails if the rtl8153a-3 patch is loaded.
- **Fingerprint ET713 (2026-11-16).** The ETS request is 0x880 bytes: word 0 = 0xE0, ETS frame at +0x5C, TA result at
  +0x10 of the response, response frame at +0x14; a side buffer for output goes in +4/+8 (32-bit phys) with its length
  at +0xC and byte +0x1C = 0x5A. The sensor answers only when powered: gpio21 high (LDO enable) and a low->high pulse on
  gpio116 (reset); then init_sensor/init_algo return 0 and get_raw_image (0x2d) captures in ~400 ms. The phone was on
  the CI image: RAM-boot test images must take their header/cmdline/DTB from the boot image whose pmos UUIDs match
  (`out/ci-final/...boot.img` here), and nura-testwd had to be installed on that userdata first. Details:
  plans/fingerprint.md.

## Release vs dev image parity audit, 2026-11-16
Compared the dev rootfs backup (`out/backup-nura-20261112`) with the running release image (package lists, file lists, /etc, enabled units, kernel config).
- **Kernel config:** release == `config-nura-lg-mh2lm.aarch64` in the repo. The saved dev config (Nov 7) only lacked later options (DP AUX chardev, UAS, CAMCC, S5K3M5).
- **`msm.separate_gpu_kms=1` was still on the release command line** (device package since the first bring-up; the dev image had dropped it when the DSI driver replaced simpledrm). It splits KMS and GPU into card1 + card2. Removed in device r7: one card, same renderer.
- **`FD_MESA_DEBUG=nogmem` drop-in still shipped** (tweaks r15 to r23) although the kernel fix (`extra-msm-va-align`) is in the release kernel; the dev image had removed it when the fixed kernel was flashed. Removed in tweaks r24: GNOME Shell renders in GMEM again.
- **libcamera:** dev had a locally built libcamera with the G8x sensor helpers (`libcamera-nura-sensors.patch`); the release used stock pmOS libcamera (0.8.0 fork) with slow, creeping auto-exposure. CI now patches pmOS's `temp/libcamera` aport (`pmaports/patch-libcamera.py`, pkgrel +100) and builds it.
- **Tools in the dev image missing from release:** htop, lsof, zstd, gnome-screenshot, bluez-btmgmt, libgpiod, mesa-rusticl (added to CI `extra_packages`). Intentionally not copied: compilers, `-dev` packages, meson, flatpak remote data, coredumps, the `.bak` module tree.
- **Mesa 26.3.0 (release) vs 26.2.6 (dev):** same glmark2 within noise (233-247 vs 247 on identical phone state, run with the dev libs via LD_LIBRARY_PATH).
- **The "glmark2 regression" (243 vs 534) is the GPU governor, not the image:** devfreq `simple_ondemand` starts at 257 MHz; the first run sits at 257-345 MHz (score about 250), the next run at 585 MHz (541). The same low/high pattern is in the Nov 8 and Nov 14 dev history (250, 253, 238, 247 among 500+ runs). The test now warms up first. Screen on or off made no difference to the shell (0.3 % idle, 1.9 % with the screen on); the 3.8 % reading was right after the backlight tests.
- Not differences: power profile (dev `powersave`, release `balanced`, no glmark2 effect), tuned, autologin user name, `/etc/nura/keys.conf` vs `tweaks.conf` (renamed).
- **Other sessions RAM-boot test kernels on this phone:** after a reboot the phone can come up on a RAM test kernel (`uname -v` `#85`/`#86`, `nura.testwd` on the command line) instead of the flashed boot_b. Check `uname -v` before testing the release kernel (flashed is `#7-nura-lg-mh2lm`).
- **Fingerprint bring-up (2026-11-16, tests/phone/tz, plans/fingerprint.md).** `/dev/egista` + `egista.py`: trustlet loads,
  sensor powers, init chain returns 0, raw capture works; enroll_init still aborts the TA instantly (open).
  Hard-won facts: the real persist-lg partition is `drm` (not `p_persist_lg`); the egista TA reads `calibration.bin` via
  QSEE listener 0x7000 (GP file service; registers: ids from qseecomd's .data table, 0xa 0xb 0x1100 0x2000 0x3000 0x4000 0x7000
  0x9000 0xb000 0xc000); init_sdk's key comes from `keymaster64` request {0x205,2} and is bound to the running egista
  instance (fetch after every reload); a call that ends in SMC -EINVAL/-23 kills the instance, `EGISTA_IOC_RELOAD` recovers.
  A RAM boot needs an ssh session open at all times (nura-testwd resets after 120 s); a second session on the same phone can
  silently replace your RAM kernel - check `uname -v` first. mdt+segments image order, 32-bit ARM trustlet: code mixes
  A32 and Thumb, so xref scripts must try both (A32 `add rX, pc, rY` after `ldr rY,[pc,#]`).

- Fingerprint LHBM (LG G8x r66456): the stock DT `lge,mdss-dsi-fp-lhbm-command` holds `cc 11` = OFF; LG's kernel rewrites that byte to
  0x13 for ON. Copying DT sequences verbatim can silently send the "off" variant; check the vendor kernel's ddic ops for payload patches.
  The sensor sits at x 540, y 2107, r 98 px (LineageOS mh2lm overlay), and the panel only boosts pixels the content draws white.
- libRbsFlow capture = open SPI 0x2a, 0x22/0x12 {temp 0.1 C, 0}, get_image 0x8, close SPI 0x2b; "scan start" is a host-side flag.
  Reading IMEM (tz-log 0x146bf720) from Linux hard-hangs the phone. 

- ET713 trustlet: enroll_init aborts the TA when no background calibration is loaded (NULL background pointer). Generate it
  with the inline request (outer id 0xE3, cmd 0xd2 type 7) before enrolling; found by emulating the TA with unicorn.
- egista TA addresses: use VAs from the segments (egista.mdt/.bNN), not offsets in a concatenated blob; the TA ships a full
  dynamic symbol table, so check DT_SYMTAB before hand-naming functions.
- unicorn on macOS (2.1) crashes in its JIT; run it in the Linux container instead.
- ET713 enroll needs get_image -> get_image_ipp (0x2e) -> do_enroll per touch; identify must follow the capture within
  1 s (no 0x2e in between). Calibrate with the LHBM spot lit, the same as the captures.
- GP file listener (libdrmfs) reply: +4 errno, +8 byte count, data from +0xc; big files arrive in 0x7d000 chunks.

## Package repository live, 2026-11-17
- CI signing with the stable key failed indexing ("UNTRUSTED signature") until the public key was also copied to `$WORK/config_apk_keys/` so the build chroots trust it.
- GitHub Pages had to be enabled (`gh api -X POST repos/<owner>/<repo>/pages -f build_type=workflow`); deploy-pages returns 404 otherwise.
- Phones from before device r8 need the key and list installed by hand once: copy `nura-g8x-2026.rsa.pub` to `/etc/apk/keys/` and `nura-g8x.list` to `/etc/apk/repositories.d/`, then `apk update && apk add nura-g8x-tweaks && apk upgrade`. After that the system test group passes 3/3.

## Low glmark2 / busy gnome-shell on RAM-test kernels, 2026-11-17
- Suite on test kernel #86: glmark2 257 vs 534 baseline, gnome-shell 84% CPU at idle. Not a GPU or shell regression: the RAM image was repacked (devtools/repack-ci-ram.py) from a pre-r7 CI boot image whose cmdline still had `msm.separate_gpu_kms=1`, so dmesg shows "msm_dpu: no GPU device was found" and mutter copies frames between card1/card2.
- The GPU governor cannot be forced (`performance` → I/O error, GMU-managed); with the split the score stays ~310–380 at any clock.
- Fix: repack-ci-ram.py strips the flag; the gpu_benchmark test warns when it sees it in /proc/cmdline instead of reporting a regression.

## Fingerprint end to end: how it was done, what failed and why (2026-11-08 to 2026-11-17)
Result: Egistec ET713 under-display sensor unlocks the GNOME lock screen. Stack: own QSEECOM-style kernel module
(`/dev/egista`) loads LG's egista trustlet -> `egistad` (Python, owns the TA, its file service, touch trigger, LHBM spot,
haptics; line protocol on `/run/egistad.sock`) -> libfprint `egis_et713` virtual-device driver -> fprintd ->
`gdm-fingerprint` PAM + Shell extension drawing the sensor circle. Tests: `zsh tests/run.sh --only fingerprint`.

**Techniques that worked**
- Talk to the vendor trustlet directly instead of porting the Android HAL (libhybris route judged too heavy). Reverse the
  request format from LG's userspace libs (libRbsFlow, libdrmfs, qseecomd) and replay it from Python (`egista.py`).
- Emulate the TA with unicorn when it dies silently. The 32-bit ARM TA has a full DT_SYMTAB, so load segments at their
  real VAs, stub QSEE syscalls, and run the failing command: it pinpointed the enroll abort (NULL background buffer =
  no calibration) in minutes after days of black-box probing. Run unicorn in the Linux container (macOS 2.1 JIT crashes).
- Read what the stock HAL does in order and copy that order exactly: per touch get_image -> get_image_ipp (0x2e) ->
  do_enroll; save = enroll_uninit then save(gid 0, fid); identify within 1 s of capture.
- Implement the TA's file service (listener 0x7000, GP fs) yourself and log every call; most "TA errors" were our
  replies. Keep a `.orig` of every file the TA writes.
- Trigger captures from the touchscreen (finger-down inside the sensor circle), light the LHBM spot only while capturing.
- Keep the daemon in Python and the libfprint driver thin (socket client, GTask thread, report on the main context
  captured at open). Fast iteration: edit, scp, restart egistad, no rebuild of libfprint.
- Build libfprint on the phone (same toolchain/ABI), keep the original .so as `.orig`.
- Verify each layer alone before the next: egista.py -> egista_enroll.py with on-screen prompts -> egistad via `socat`
  -> fprintd-enroll/verify -> lock screen.

**What failed and why**
- Polling captures continuously: the TA crashed after ~5 min. Capture only on touch.
- Enroll stuck at 0%: missing the ipp step (0x2e). Endless "try again": calibration generated with the spot off; it
  must match capture lighting (delete calibration.bin to regenerate lit).
- Save returned -1/-3: wrong order (save before uninit) and a listener buffer smaller than the 0xfa040-byte template
  (chunks of 0x7d000); 0x7000 needs a 2 MB buffer.
- Calibration/template never persisted: fs reply fields swapped (+4 is errno, +8 count). Template not loading after
  reboot: `.orig` backup was taken on the second chunk and truncated chunk 1; back up only at offset 0, open r+b otherwise.
- verify NOMATCH (status 9 "permission denied"): ran 0x2e between capture and identify, missing the 1 s window.
- fprintd NOMATCH on a real match: parsed the wrong words (fid is +0, match flag +8). Log raw output before parsing.
- Matched a deleted finger: gpfs remove (cmd 2) was unimplemented, so delete left the template file.
- Tiny unreadable fb text: draw a big font yourself. Unbinding vtcon to own fb0 broke display; keep fbcon bound.
- Bench started with the panel asleep: black screen, needed a RAM reboot. Start with the display on.
- `pkill -f egista_enroll` killed its own ssh shell (pattern matched its own command line); use `egista_enrol[l]`.
- libfprint: no `fpi_device_get_main_context`; capture `g_main_context_ref_thread_default()` at open instead.
- Lock screen: circle vanished on rotation (map sensor coords per orientation, divide by monitor scale); touches dead
  after a gdm restart (stale evdev fd: reopen per wait); green spot on any tap (filter touches to 1.6 R of the circle).
- GDM greeter: extensions do not run there (no circle), and a fingerprint login cannot unlock the keyring, giving a grey
  session. Made the greeter password-only via a gdm dconf profile; fingerprint is lock-screen only (stock GNOME does
  the same on laptops). Back-to-back gdm restarts broke user@ (grey screen): `systemctl restart user@<uid>` then gdm.

**Packaged (2026-11-17).** Kernel r7: `0002-nura-egista-fingerprint.patch` (qseecom app-load + raw SCM, in-tree
`drivers/misc/egista`, CONFIG_NURA_EGISTA=m), generated from pristine 7.0 + 0001 + extra-qseecom-*.py + extra-egista.py.
Tweaks r26: egistad, a private libfprint 1.94.9 build (`-Ddrivers=egis_et713`) in /usr/lib/nura-g8x/lib that fprintd
loads via LD_LIBRARY_PATH in its drop-in (system libfprint untouched, same pattern as hexagonrpc/libssc), modules-load,
seed of the factory calibration from partition `drm`, firmware loader copies egista.* from modem, PAM, extension
(enabled by gschema override), greeter dconf, polkit dialogs accept a finger. Tested on the phone: packaged egistad +
fprintd see the enrolled finger, fingerprint test group 6/6.
- Do not regenerate the whole 0001 kernel patch with mkpatch.sh: kernel-src scripts were already ported to 7.4-rc1 and
  fail on 7.0. Put new kernel work in its own patch on top of 0001.
- abuild's default_prepare applies every `*.patch` in source from $builddir; with builddir=$srcdir (several bundled
  projects) name them `.diff` and apply by hand.
- No DT node: egista.ko has no of_match, so it is loaded by modules-load.d; the sensor GPIOs are hard-coded in the driver.
- sudo is left password-only: pam_fprintd would wait for a finger on every ssh sudo.

## OTA updates (kernel included), 2026-11-17
- `nura-update` (tweaks r27) = `apk update` + `apk upgrade -a` + `nura-boot-update`; `nura-update --check` lists pending
  updates. Tested from the phone itself: r6 -> r7 kernel and tweaks r26 -> r27 from the GitHub Pages repository, boot_b
  updated, reboot came up on the OTA kernel (#8) with the in-tree egista driver; full suite 67 pass, 0 fail.
- pmOS's own path (`deviceinfo_flash_kernel_on_update`) cannot work on the G8x: boot-deploy takes the slot from
  `androidboot.slot_suffix`, which LG's bootloader does not pass, and would look for a partition named "boot".
  nura-boot-update gets the slot from qbootctl, checks the ANDROID! magic, size, and that the image carries the running
  system's pmos_root/boot UUIDs (the same guard as devtools/flash-boot-safe.sh), keeps the old partition in
  /var/lib/nura-ota/boot_<slot>.prev.img, reads back and restores on mismatch.
- apk runs package post-upgrade scripts before triggers, so mkinitfs/boot-deploy rewrite /boot/boot.img after the tweaks
  post-upgrade has run. `nura-boot-update.path` (PathChanged=/boot/boot.img) catches it; the post-upgrade call alone
  would miss the kernel of the same transaction. Check `journalctl -u nura-boot-update` after an upgrade.
- Cosmetic: `tr: write error: Broken pipe` in the journal comes from `grep -q` closing the UUID pipe early.
- glmark2 on a cold GPU clock still scores ~250-275 now and then in the full suite (520 on rerun); not a regression.
- Lock-screen fingerprint went dead after 30 s (2026-11-17, tweaks r28): pam_fprintd's default timeout ends the
  gdm-fingerprint conversation and GNOME Shell does not start a new one on the same lock screen, so the circle stays
  but nothing listens (no IDENTIFY in the egistad log, no haptics). gdm-fingerprint now uses
  `pam_fprintd.so max-tries=100 timeout=86400`.

## Fingerprint UI, sudo/polkit, LHBM and the panel lock (2026-11-17, kernel r8, tweaks r29)
- Lock screen and polkit dialog hold a Clutter grab: anything drawn outside them cannot be touched, and a touch on the
  circle reached the lock screen's tap gesture and opened the PIN pad. The extension draws one layer inside whichever
  actor holds the grab (unlock dialog, polkit dialog, else uiGroup) and rebuilds it when that host is destroyed.
- GNOME mobile lock screen: fingerprint mode = clock page + circle + "Use PIN"; PIN mode = pad + "Use fingerprint"
  (follows `_promptBox` translation-y). egistad only captures while the shell reports the circle shown (UI socket
  /run/egistad-ui.sock: WAIT/DOWN/UP/MATCH/NOMATCH/IDLE, SHOW/CANCEL). GNOME's "(or place finger on reader)" hint is
  dropped in PIN mode via InjectionManager on AuthPrompt.setMessage. St: `children:` in a constructor is not accepted
  in GNOME 48 (the error silently aborted the lock hook); a transparent CSS border still shows the background.
- pam_fprintd default timeout (30 s) ends gdm-fingerprint and GNOME does not restart it on the same lock screen:
  `max-tries=100 timeout=86400` there.
- sudo-rs has no PAM file by default (falls back to "other"); pam_fprintd does not skip ssh for sudo-rs (no
  PAM_RHOST): nura-fp-local walks the process tree for sshd. pam_exec runs helpers with the caller's real uid
  (sudo/polkit: the user) unless `seteuid` is given. The test image's NOPASSWD rule hid all of this; the CI image
  password is the workflow's IMAGE_PASSWORD.
- Greeter: /etc/dconf/db/gdm.d only applies with DCONF_PROFILE=gdm, which the GDM 48 greeter shell (systemd user
  service of the dynamic gdm-greeter user) does not get; nura-greeter-nofp writes the key into that user's own db.
- Optical sensor: bright pixels next to the spot (terminal, keyboard) ruin captures; a black ring around the circle
  fixed sudo matches (lock screen was dark already). Capture right after LHBM on is dim: wait 60-150 ms.
- LHBM on the R66456: spot-only commands (lhbm_mode 1/2/4) give images too dim to use. LG's ready sequence: bank-0 cf
  writes and the small bank-0x80 d3 table only add flicker; the large bank-0x80 d3 table is required and switches the
  whole panel to HBM gamma (green, brighter) for the capture: there is no spot-only HBM, Android hides it with a dim
  layer. Default now `lhbm_skip=0x27fe` + a 45 % dim layer while the finger is down (full black was too distracting).
- Hard resets (pon_reason HR, journal just stops) on unlock: egista wrote DSI with no panel state check and no
  coordination with backlight writes (auto-brightness). Kernel r8: panel-lg-r66456 has a lock around ready and all
  writes after the on sequence, and exports r66456_run_locked(); egista sends the spot sequences only through it
  (-EAGAIN when the panel is not on); egistad also checks DPMS. Repeated key presses on a hung phone also give HR.
- Out-of-tree rebuild of one in-tree module for the running kernel: no MODVERSIONS, so a Module.symvers listing the
  module's undefined symbols (any CRC) + `make modules_prepare` + `make M=<dir>` gives a loadable .ko.

### Stock-GNOME fingerprint switch (tweaks r30)
- LG G8x Tweaks > Fingerprint > "Nura fingerprint experience" (`FP_CUSTOM`, default 1). Off keeps the whole sensor
  stack (egista, egistad, libfprint driver, fprintd, gdm-fingerprint PAM) and only turns off our additions: the shell
  extension watches /etc/nura/tweaks.conf and stops (no socket, no overlay, no setMessage injection), and
  nura-fp-local fails, so sudo and polkit skip pam_fprintd. With no UI connected egistad captures on any touch and lights
  the spot itself, so GNOME's own lock-screen prompt ("or place finger on reader") works unaided.
- polkit-1 now also gets the nura-fp-local gate line (the same helper skips ssh for admin requests).

## One GPU fault in a camera app still happens with the 64 KiB VA kernel fix, 2026-11-17
- Kernel r8 (extra-msm-va-align) was running when `*** gpu fault ... source=CCU` hit once in 3.3 h (iova 64 KiB aligned) while Snapshot was taking photos. Afterwards every new Snapshot launch failed `gdk_gl_context_make_current()` and segfaulted in `gsk_renderer_render_texture` (3 cores), and `dsi_err_worker` logged 69 errors in the next minute (the dark screen).
- Not reproducible on demand: ~100 libcamera captures, 60 pipewire streams into a GL window, 190 full-size offscreen `render_texture` shots and all three together with a glmark2 loop gave 0 faults. Scripts were throwaway (cam loops, gst `pipewiresrc ! glimagesink`, a GTK4 `render_texture` loop).
- Mitigation shipped in tweaks r32: `/usr/lib/environment.d/50-nura-nogmem.conf` (FD_MESA_DEBUG=nogmem for the whole user session; glmark2 score unchanged). Off switch: `FD_MESA_DEBUG=` in /etc/environment.d/50-nura-nogmem.conf. Test: gpu/gmem_workaround_active.
- Separate bug, not fixed: reopening a camera right after a capture hangs about 1 in 3 times with no gap (0 of 9 with 1 s or more). `cam` waits for frames, V4L2 buffers queued, no kernel message, but the VFE interrupt counter jumped by ~550 000 during the hung run (IRQ storm in vfe0). Recovers on the next open. The camera tests now open each camera twice and fail on any new GPU fault, so they catch it.

## Charge limit overshoot (kernel r9, 2026-11-22)
- Cause: the `qcom_fg` limit worker paused charging once, but the charger could resume above the end threshold and nothing paused it again (battery reached 72% with a 60% limit).
- Fix (kernel package r9, patch 0003, git commit in the 7.0 tree): the worker re-pauses whenever STATUS reads Charging while paused, polling every 30 s.
- Test: `power/charge_limit` checks enforcement both ways (raise limit: must charge; lower below capacity: must stop).
- Build env (devtools/kbuild): the kernel release must be exactly `7.0.0-sm8150` or the phone's /lib/modules does not match and wifi, audio, camera and remoteprocs all fail. The git tree adds `-g<hash>` (LOCALVERSION_AUTO) and `+`; build.sh disables the first and sets `LOCALVERSION=`. A killed build can leave a truncated `.cmd` file (delete it).
- `repack-ci-ram.py ... --prod` makes the flashable image without the test watchdog.

## Crash on suspend: fastrpc use-after-free (kernel r10, 2026-11-22)
- Symptom: the overnight standby test died on the first suspend; that evening the phone reset about every 20-30 min on idle suspend (USB or battery). Last journal line `PM: suspend entry`; when pstore caught it: NULL deref at 0x5e8 in `fastrpc_context_put` from `fastrpc_context_put_wq`. Some resets left no log, and once the SLPI crashed (`err_qdi.c ... sensor_process`).
- Cause: the `nura-sensors-sleep` hook stops hexagonrpcd-sdsp right before suspend. `fastrpc_device_release()` dropped pending calls and freed the session's maps and `fl`, but the DSP still answered an in-flight call; the answer queued `put_work`, which then freed the context's already freed maps.
- Fix (patch 0004): release removes each pending context from the idr (late answers find nothing), flushes its `put_work`, then drops it; `fastrpc_context_free` only removes its own id. A call that is never answered is leaked (small) instead of freed under us.
- Test: `devtools/power/suspend-cycles.sh` (real `systemctl suspend` with a sensor client, RTC wake). Old module: reset on cycle 5. Patched: 15/15, then 30/30.
- Pitfall: /tmp is cleared on reboot; keep test scripts in /var/lib on the phone.

## Standby follow-ups (2026-11-24)
- fastrpc crash on suspend came back with the r10 patch: `fastrpc_rpmsg_callback` completed the caller before queueing
  `put_work`, so the caller could return, close the fd and free `fl` while the work was still unqueued (flush found
  nothing). Queue first, then `complete()`, and `flush_scheduled_work()` in `fastrpc_device_release()` (patch 0004,
  kernel r11). 30/30 suspend cycles and the short standby test ran without a reset.
- The PMIC RTC does not hold wall-clock time (it reads 1970 here). An absolute epoch in `wakealarm` never fires; the
  daemon now writes `+N` seconds. A 10 minute test phase slept 53 minutes until USB woke it.
- A deploy with `cp` over `/usr/libexec/nura-standby` left it mode 644: systemd retried 270 times (status 203/EXEC).
  `nura-standby` now logs why it waits, is blocked or fails to suspend (`journalctl -u nura-standby`).
- The phone's Wi-Fi address changes (DHCP): use `lg-g8x.local` (avahi), never a fixed 192.168.2.x.
- Lock-screen fingerprint died on the first suspend while locked: libfprint 1.94 cancels a running verify with
  "Cannot run while suspended" when the driver has no suspend/resume vfuncs, pam_fprintd then ends and GNOME does not
  restart it. The egis_et713 driver now implements both (the wait lives in egistad, a socket read that continues after
  resume). Tweaks r33. Verified: verify survives a suspend while locked; a real finger after resume still to be confirmed.
- `dsi_err_worker: status=5` (TIMEOUT|FIFO) shows up about 10 s after a panel enable, i.e. around the idle blank. The
  worker recovers it, no visible effect; not fixed, link to the earlier unplug-time reset unproven.

## Suspend resets: two real causes, and the workarounds replaced (kernel r12, 2026-11-25)

How the resets were finally caught:
- pstore (ramoops) works and systemd-pstore moves the records to /var/lib/systemd/pstore at boot, but it overwrites them on the next boot: copy them right away. With `no_console_suspend pm_debug_messages ignore_loglevel` and a 3 s `pm_freeze_timeout` the console shows the last suspend steps.
- Test traps that looked like resets: the RAM-test watchdog (nura-testwd) only sees established ssh connections, so short polling sessions let it reboot the phone (hold an unauthenticated TCP connection to port 22 open instead, out/ncloop.sh); an open ssh session is a sleep block inhibitor; a module copy over USB can be cut short (verify the .ko count); `monitor-sensor` run with `su` gets no sensor claims (run it in the user manager: `systemd-run --machine=user@.host --user`).
- Silent resets at suspend entry (no panic, no lockup report): the sensor DSP region `fastrpc_mem` was a reusable CMA pool. fastrpc hands the whole range to the SLPI/ADSP VMs with qcom_scm_assign_mem and never takes it back, while the kernel kept using those pages for page cache and user memory. A hypervisor stage-2 fault resets the SoC with no log. The sensors sleep hook stops hexagonrpcd right before suspend, which churns memory, so the last console line was always the fastrpc release. Evidence: 60/60 cycles with the hook disabled vs. a reset after 3 with it. Fix: the region is `no-map` (DTS), and fastrpc refuses a reusable region (patch 0004). Correction 2026-11-26: this ended only this one cause; suspend resets continued until patches 0010-0014 (see the sections below).
- Modem watchdog at WoWLAN suspend entry, followed by hangs (watchdog bark, hard lockup, hung task): the WCN3990 firmware runs on the modem and sends HTC control messages ath10k did not know (NACK_SUSPEND 7, WAKEUP_FROM_SUSPEND 8; ath11k/ath12k handle them). ath10k dropped them ("ignoring unsolicited htc ep0 event") and slept while the firmware expected a wake. Patch 0011 aborts the suspend on either. Evidence: 51 cycles with WoWLAN off, no modem crash; with it on, a crash every 3 to 40 cycles.
- The modem crash recovery then hung in IPA: the GSI refused to restart the AP command channel, ipa_runtime_resume only logged it, and the crash cleanup waited forever on the stopped channel, blocking every later suspend (freezer wq_busy) until the hung-task panic. Patch 0010 fails the resume instead and logs the GSI state.
- NetworkManager takes WoWLAN devices down and up on every wake (nm-manager.c do_sleep_wake, on purpose): that is the "deauthenticating by local choice" and the "failed to remove key -110" after every resume. Open: it drops every Wi-Fi connection at each wake.

Workarounds replaced by fixes (audit: research_notes/patch-audit.md):
- DSI `dsi_err_worker status=5` at every blank: the panel sent display-off/sleep from `.unprepare`, which (with prepare_prev_first) runs after the interface stopped but before the DSI video engine is stopped. Moved to `.disable` (patch 0006). The DSI error worker could also write registers after the host was powered off; it is now cancelled first (0007). Status 5 still appears at suspend entry: open, logged by 0005.
- fastrpc: contexts now hold a reference on their user, and whoever takes a context out of the idr owns the DSP-answer reference; no system-wide flush (0004).
- SLIMbus: the NGD controller is brought up from the QMI service and SSR/PDR events instead of a one-shot timed wait, which lost the race on about 1 boot in 5 (0008).
- Charge limit: the charger keeps a requested pause and re-applies it after every re-detection; the 30 s re-pause poll is gone (0009).
- nura-usb-replug removed: its cause (random NCM MAC) was fixed by nura-usb-mac, and it toggled usb0 for no reason.
- Reboots that hang forever (seen after RAM tests, blamed on "mismatched modules"): a failed rpmsg probe deadlocked. rpmsg_dev_probe destroys its endpoint on failure, and qcom_glink_destroy_ept unregistered the rpdev being probed, so device_del waited for the device lock held around that same probe. The stuck probe then blocks wait_for_device_probe in every reboot. A fastrpc probe failure (new module refusing the old DTB's reusable region) triggered it. Patch 0012 leaves the rpdev to qcom_glink_rx_close, where the remote's close removes it.
- A Bluetooth "firmware download" failure seen once was caused by a test that disabled a CPU idle state; not a bug.

## SIM bring-up, 2026-11-26 (kernel r9; SIM still not usable)
Found and fixed:
- No carrier profile (MCFG) could be selected. qmicli 1.39.1 segfaults in `--pdc-load-config`;
  `devtools/modem/nura-mcfg.py` speaks QMI PDC over QRTR (list, selected, load, activate). All 25 profiles in the
  modem's own list are North American or Korean; ROW_NA activates, and the modem restarts itself cleanly. Loading
  another .mbn from the firmware directory is rejected by the modem (error 41, invalid id).
- A selected profile was lost at every boot: rmtfs runs with `-r` (modem EFS writes stay in RAM). With a drop-in
  (`unit/modem/rmtfs-writable.conf`) it persists across a verified reboot. The EFS partitions (modemst1, modemst2, fsg,
  fsc) were backed up first to out/efs-backup/ (not in git: they hold the IMEI).
Open:
- Activating the USIM provisioning session wedges the modem's SIM software. Before it, `--uim-get-configuration`
  answers ("personalization features: all disabled", so no carrier lock); from 2 s after it, that request times out,
  the USIM stays in "detected" (or "check-personalization-state") and never reaches "ready". Same with the radio
  offline or online, with ModemManager stopped, and with the PIN lock disabled. While it hangs the modem makes no
  rmtfs, tftp or QRTR lookup requests and the kernel logs nothing (out/probes/simsteps.sh, simtrace.sh). Finding the
  cause likely needs the modem's own (DIAG) logs. So SMS, data and calls are untested, and nothing for
  automatic provisioning is packaged yet.
- `qmicli --dms-set-operating-mode=reset` leaves the modem offline without restarting it. A manual SIM power
  off/on leaves the card "power-down" until the modem restarts.
- Test traps: a delayed `(sleep 1; reboot) &` over ssh never ran: verify a new /proc/sys/kernel/random/boot_id.
  `systemctl daemon-reload` does not restart rmtfs, so a changed ExecStart only applies after a reboot.

- Worldwide profiles (research_notes/mcfg-world-profiles.md): the G8x modem partitions only hold North American and
  Korean MCFG_SW. The vayu (Poco X3 Pro, SM8150-AC) EEA ROM has 177, 70 of them European. Each .mbn names its ICCID
  prefixes and PLMNs in its MCFG_TRL trailer; `devtools/modem/nura_mcfg_select.py` picks from that (fallback: common ROW).
  Not yet tried: whether the LG modem accepts them (signed by Xiaomi). They are proprietary: import on the device, never
  commit or package them.
- Leading hypothesis for the wedge (unproven, research_notes/sim-hang-rootcause.md): LG's simlock code logs
  "waiting vss init" until an LG Android client connects to the modem's VSS QMI service (800). The firmware ships its
  F3 message database (qdsp6m.qdb), so DIAG logs would be readable (needs diag-router and SCAT).

## Modem restart reset the whole phone: ath10k MSA ownership (2026-11-26, patch 0014)
- Symptom: any crash of a running modem with Wi-Fi up reset the SoC with no log (the log ends at "ipa: received modem
  starting event"); after a modem watchdog during suspend it showed as a CPU hard lockup (soft-lockup panic).
- Reproduce: `echo 1 > /sys/kernel/debug/remoteproc/remoteproc1/crash` with Wi-Fi connected. Cause, shown by A/B on one
  driver build: ath10k_qmi_event_server_exit() gives the WLAN MSA memory back to Linux during the crash.
- Traps: earlier "unload ath10k, then restart the modem" tests did not exclude Wi-Fi. A driver reloaded by hand never
  reruns the MSA setup (firmware says "already registered"), so a later crash logs "failed to assign msa map
  permissions: -22" and Wi-Fi stays dead until reboot (unchanged upstream behaviour). `qcom,msa-fixed-perm` is wrong
  here (modem crashes at boot). `ping` without `-I wlan0` can succeed over USB and hide dead Wi-Fi.
- Still open: why the modem watchdog fires at suspend entry with WoWLAN (seen once in 75 cycles on r12).

## Where suspend work stands (paused 2026-11-26, cellular first)
Test setup, important: runs used kernel #13 RAM-booted (pkgrel 12 sources + 0013, plus the 0014 ath10k module
installed by hand; DTB = the device r9 one). The phone's installed packages are old: linux r8 (what is flashed),
device-lg-mh2lm r8, nura-g8x-tweaks r30, while the repo has r12/r9/r33. device r9 only changes the DTB; tweaks r31-r33
(camera GPU workaround, fingerprint, standby) were NOT on the phone.
- Run 1 (0001-0013, nura-sensors-sleep hook moved away): 74 cycles ok, reset at 75 = modem watchdog at WoWLAN suspend
  entry, then the SSR reset fixed by 0014 (the link between the two is inferred from the matching signature).
- Run 2 (with 0014): stopped by the user after 1 cycle. So not validated: 0013 and the hook removal over 150 cycles,
  and 0014 with a real modem crash during suspend (verified only with injected crashes while awake).
- Open: cause of the modem watchdog (0011 was already in and it still happened); DSI status=5; NetworkManager
  cycling WoWLAN on wake.
- linux pkgrel bumped to 13 for 0014 (not yet built as a package). Not yet done: tests/run.sh, flash, release. hook /var/lib/nura-sensors-sleep.off stays moved.

## SIM initialisation SOLVED: LG vendor handshake (2026-11-26)
Root cause (shown by modem F3 logs): LG's simlock.c loops on "waiting vss init" during USIM init until an AP client
sends Android's "server connect" request to LG's QMI service 800: msg 0x602, TLV 0x01 u32 0
(libril-qc-hal-qmi.so). With it the USIM goes straight to ready/ready. (0x602 answers with a QMI error but the
modem then sends indications and the wait ends.) Not it: 0x600, 0x603, 0x604, 0x60e, 0x610, 0x612, and 0x705
value 19 (lge_qcci_data.so's data-client connect). resim (706, msgs 0x601=1 + 0x600, used by /vendor/bin/ipd) alone
does not release the wait either.
Service: unit/modem/nura-lge-modem{,.service} (connects to 800 and 706, also after modem restarts). Verified on a
fresh boot and across a modem restart: app ready. Installed by hand on the phone, not yet packaged.
Open, radio: after the SIM is ready, setting DMS mode online leaves GSM/WCDMA/LTE in "power-save" and registration
"not-registered". With ModemManager stopped and mode still "shutting-down" it reports "not-registered-searching"
(no cells seen). A resim client connected late changes nothing. Active profile is still ROW_NA (deactivation did not
survive a reboot); loading vayu ROW_Commercial is refused (PDC indication error 34 = QMI AuthenticationFailed): the LG modem
presumably verifies the profile signature (inferred from the error name, one profile tried), so other vendors' MBNs may be unusable. nura_mcfg_select.py would then only
helps with profiles LG signed (the 25 NA/Korea ones, or EU ones from an LG firmware if any exist).

## Reading modem logs on this phone
- On the phone: ~/diag (linux-msm/diag, built), ~/scatenv (fgsect/scat), ~/qdsp6m.qdb, ~/diagcap.sh
  (out/probes/diagcap.sh SCRIPT: relay, diag-router, scat, then SCRIPT). diag-router must be running BEFORE the modem
  starts: restart the modem inside SCRIPT (`echo 1 > .../remoteproc1/crash`, safe only with patch 0014).
- Decode on the Mac: devtools/modem/diaglines.py (plain F3 from the pcap) and diagterse.py (QShrink4 terse messages
  from the qmdl; SCAT misreads them; only offset-12 matches are reliable). qdb: zlib data at offset 64 of
  qdsp6m.qdb. Captures hold IMSI/IMEI: out/diag*/ stays out of git.
- LG's Android partitions are still on the phone (mount /dev/disk/by-partlabel/{system,vendor,product}_b read-only).
  Blobs pulled for analysis are in out/vendx/ (proprietary, not in git).

## Release validation, kernel r13 / tweaks r34 (2026-11-26)
- RAM-booted, userspace equal to tweaks r34 (sensor sleep hook removed), full suite on two fresh boots: 66 pass,
  0 fail. 150 suspend cycles with WoWLAN: 150 resumes in one boot, no oops, no modem restart; 4 suspend attempts
  were refused because Bluetooth timed out (-110).
- After those cycles: Bluetooth stayed dead ("SSR or FW download time out") until a reboot. Open.
- Also after the cycles all three cameras hung: vfe0 raises about 1 million interrupts and no frames arrive, with
  the GPU or CPU soft ISP alike (the reopen hang noted on 2026-11-17; two cameras failed the same way on r8). Open.
- Two post-stress suite failures are test artefacts: gpu_driver reads a boot message that has rotated out of the
  log, and the fingerprint tests time out while egistad waits for a touch on the lock screen.
- glmark2 about 245 against a 534 baseline is not a kernel regression: the flashed r8 gave about 230 the same day.
  The cause of the two score levels is not known.
- The r8 module set on the development phone had a hand-installed test fastrpc.ko; flashing a packaged kernel
  replaces it. devtools/modguard must be removed before relying on a packaged kernel (it has no module set for it).

## Radio stays off while the USIM session is open (2026-11-27, flashed r13)
- Correction to "SIM initialisation SOLVED": msg 0x602 to service 800 releases the simlock wait, but the primary GW
  provisioning session must also be activated (qmicli --uim-change-provisioning-session). It had existed already in
  the earlier runs (probably opened by an earlier step or ModemManager; not checked). 706 and msg 0x705 are not needed
  for it (0x705, LG's set_instance_id, answers success and changes nothing).
- The radio works: with the SIM still stuck the modem camps on German LTE in "limited" service (RSRP -84 dBm).
- Repeatable: within seconds of the session opening, GSM/WCDMA/LTE go to "power-save"; closing the session brings
  searching back. While open: USIM and personalisation "ready", PIN disabled, EF_IMSI reads fine, but NAS
  get-home-network fails with NotProvisioned. LTE RRC logs "Deep sleep indicated by CM" at that moment.
- Not it: manual network selection (QMI error Internal), force search, low-power/online cycling, switching the
  carrier profile from ROW_NA to ROW_OPEN_CA (that one is now the persisted selection in modem storage; deactivating
  did not work).
- Unanswered modem indications on service 800 after 0x602 (0x67a, 0x706, 0x61d, 0x676): LG's qcril only forwards
  indications to Android; 0x61d carries a carrier/country state ("OPEN,EU,NOT_READY,NOT_READY").
- Next lead: why call management never gets the subscription (no CM F3 messages in captures so far). Many subscription
  scoped DIAG messages are wrapped in command 0x98 (8 byte header); diagterse.py skips them.
- Do not `systemctl restart rmtfs` to change its mode: the phone reset when a script did (silently; the restart as
  trigger is inferred). The dev drop-in 50-nura-dev.conf picks writable storage at boot instead (RAM test + flag file).

## Release v2026.11.26.1 flashed (2026-11-27)
- CI failed twice on patch 0005 because sha512sums were not in source= order (every hash was right).
- CI boot image RAM-tested, then flashed: suite 64 pass, 3 fail, all for lack of the home Wi-Fi (link, throughput,
  Wi-Fi after resume). Suspend cycles on the flashed system are still to be run with Wi-Fi.
- Previous boot_b saved on the Mac: out/rel-v2026.11.26.1/boot_b-before-r8.img.
- Found after a reboot: airplane mode on (all radios soft-blocked, saved state); cause not found in the logs.

## Cellular registration SOLVED: carrier configuration auto-selection (2026-11-27)

- Cause of the power-save: MCFG auto-selection by ICCID. When the USIM session opens, MCFG looks
  for a carrier configuration for the card and tears the subscription down for a refresh
  (`cm_ph_cmd_deactivate_subs`, DIAG "Deep sleep indicated by CM", `MCFG_STACK_DEACT_STM`). On this
  firmware the refresh never completes, so GSM/WCDMA/LTE stay in power-save and NAS reports the
  home network as NotProvisioned. The PDC "Get Feature" (0x2D) indication showed selection mode 3
  on both slots.
- Fix: PDC "Set Feature" (0x2E) per slot: selection mode 0, carrier 0, flex mapping 0, refresh
  mode 1 (what qcril's `qcril_qmi_pdc_disable_modem_update` sends). It is read when the modem
  starts, so it needs writable modem EFS (`rmtfs` without `-r`) and one more boot. The first
  attempt seemed to work only because `rmtfs -r` kept the RAM copy across a modem restart.
- Result: registered home on simplytel, 262-02, GSM indoors at -98 dBm. A scan also sees 262-02 LTE.
  Packet service stayed detached indoors. Data, SMS and calls are not tested yet (weak signal).
- Not the cause, checked: NAS dual-standby preference (0x5C: single standby, primary subscription
  active), LG simlock (indication 0x61d reads `OPEN,EU,OPEN,EU` after the handshake), missing
  `mcfg_hw/mbn_hw.dig` (stock firmware has none either; the PDC platform list is empty on stock
  too), the carrier policy XML in the profiles (allows GSM/WCDMA/LTE), PDC client refresh
  indications (none arrive), and UIM refresh voting (only fires when the session is closed).
- Modem restarts: the debugfs crash restart is safe on r13, but the modem then does not write
  EFS, so a new setting is lost. A clean remoteproc `stop`/`start` saved it once by hand. On the
  second try it reset the phone: the last console line was `qcom_smd_qrtr ... invalid ipcrouter
  packet`. Never restart the modem from a service. The setting applies at the next boot instead.
- DIAG on this modem throttles F3 messages heavily; the CM and MCFG lines did not show up. The
  leaked MPSS `mcfg_refresh.c` (research_notes/modem-power-save-comparison.md) explained the
  state machine.
- Where the code lives: the kernel only carries QMI (QRTR, remoteproc, IPA). The SIM steps are QMI
  client policy, so they belong in ModemManager. Patches: libqmi gets PDC Get/Set Feature;
  ModemManager's qcom-soc plugin opens the primary GW session when none exists (MM never did, the
  Android RIL does) and disables auto-selection when the net port has the udev property
  `ID_MM_QCOM_SOC_DISABLE_CARRIER_AUTOSELECT` (QRTR ports have no udev device). The LG-only
  service 800 handshake stays in `nura-lge-modem`. Recipes: `pmaports/patch-modem.py` rebases the
  patches onto Alpine's current aports with pkgrel + 100 and pins nura-g8x-tweaks to those exact
  builds, so an upstream ModemManager update cannot silently drop the patch.

## Clock reads 1970 after a reboot (2026-11-27)

The PM8150 RTC (rtc-pm8xxx) counts from its last PMIC reset and is read-only
to Linux on Qualcomm phones; Android keeps the offset to real time itself. So
every boot without network started in 1970 (or at a random date). Fix, as in
mainline sm8150-xiaomi-raphael: an SDAM nvmem cell holds the offset
(`&pm8150_rtc { nvmem-cells = <&rtc_offset>; }`, `pm8150_sdam_2` enabled with
`rtc-offset@bc`, reg 0xbc 4). Once the time has been set (NTP, or by hand with
`date` + `hwclock -w`), it survives reboots (tested with two RAM boots). Before
the first write the cell holds leftover data and the first boot may show a
date like 2054. The DT change lives in pmaports/sm8150-lg-mh2lm.dts and the
device package DTB (device r10). Cellular network time (NITZ) is not used yet:
ModemManager reports no time capability for the qcom-soc modem.

## Two Wi-Fi stations at once: firmware crash on disconnect (2026-11-27)

MacSpoof's dual mode runs two station interfaces (wlan0, wlan0_ms) on the
WCN3990. Every disconnect of one of them while the other was associated
crashed the WLAN firmware, and with it the whole modem (the WLAN firmware runs
on the modem DSP): 11 of 11, always PC 0x8622f8b0. The `-110` "failed to
stop vdev" messages only follow the crash. A WMI trace (debug_mask
WMI|MAC|STA, devtools/wifi/dualsta-repro.sh) shows deauth, peer delete and
vdev down complete; the assert follows WMI_VDEV_STOP. The firmware is signed
(PIL), so the fix is in ath10k (kernel patch 0015): a WCN3990 station vdev
that is unassigned while another vdev is started stays started; the next
assignment uses vdev restart, interface removal deletes it without the stop.
30 min of MacSpoof dual mode with a new MAC every 4 min: 0 crashes.
Notes: reloading ath10k_snoc by hand skips the MSA hand-back (QMI state set
to deinit first), and the next crash then cannot recover ("failed to assign
msa map permissions"): reboot instead of reloading the module.

## Clock from the cellular network (2026-11-27)

NAS Get Network Time answers InformationUnavailable until the network sends a
time (often never on GSM indoors); ModemManager took that as "no time
support" for good. ModemManager patch 0101 treats it as supported, and
nura-cell-time.timer (tweaks r36) sets the clock from `mmcli --time` every
15 min while NTP has not synchronized it. busybox date cannot parse ISO 8601:
the helper uses Python.

## Two stations on the same access point: not possible (2026-11-28)

The WCN3990 firmware keeps one peer per MAC address. When a second vdev joins
the BSSID the first is on, WMI peer create gets no HTT peer map and no WMI
response (devtools/wifi/sameap-trace.sh, debug_mask WMI|HTT|MAC; normal peer
creation maps in milliseconds). The driver is keyed by vdev + MAC, so this is
the firmware. Frames from the AP carry the same sender address for both, so
there is nothing to work around. Kernel patch 0016 refuses at once (-95)
instead of -110 after 3 s. Use two access points on one channel.
Reboot (do not rmmod) to load new ath10k modules. A modprobe.d option written
right before a crash can be left empty (0 bytes): `sync`, or better build the
fix in.

## OPEN: suspend resets with Wi-Fi standby: WCN3990 hangs leaving WoW (2026-11-28)

Release decision (tweaks r38): WIFI_STANDBY defaults to 0, and the r38
post-upgrade switches an existing 1-3 to 0 once (marker line in
/etc/nura/tweaks.conf). The power-save-off kernel commit is kept on branch
nura-7.0-psoff-wip (not in nura-7.0, not released).

Symptom: modem watchdog ("watchdog received: SFR Init") 0.8 s after the Wi-Fi
wake-up. One crash recovers; a second suspend or crash during the recovery hung
the phone until the watchdog pretimeout panic (both r14 full test runs).

Trigger: the WCN3990 firmware (on the modem) hangs while leaving WoW when
station power save was on during WoW. Not fixed. The only crash-free driver
change found keeps power save off during WoW (kernel branch commit 68b1a00,
pmaports patch 0017, NOT to be released): it stops all crashes (6 + 10 cycles)
but the SoC then never reaches aosd/cxsd/ddr sleep (suite deep_sleep fails).
With WIFI_STANDBY=0 deep sleep works and no crash was seen. Test driver knobs:
out/suspend/wow-test-knobs.diff; loop: out/suspend/loop-tune.sh.

How it was isolated (devtools/wifi/suspend-probe.sh, public 2.4 GHz hotspot,
DTIM 1):
- not our r14 Wi-Fi patches: the r13 ath10k modules crashed on the 1st cycle
  (r13 passed 150 cycles earlier on the home network, so the network matters;
  not re-tested at home)
- not SIM/modem radio, ModemManager, writable rmtfs, packet patterns, the P2P
  device vdev, or CX/DDR power collapse (deep cpuidle states disabled)
- `wowlan` debug logging (debug_mask 0x100036) hid it (6 of 6 passed)
- a temporary 3 s delay before the host wakeup indication moved the crash with
  it (0.79 s after sending), so the trigger is the wakeup, not device resume
- `iw wlan0 set power_save off`: 10 of 10 passed
- power save off *after* the wakeup: crashed on the 1st cycle (already stuck)
- off before WoW, on after: 6 of 6; same as a clean driver: 10 of 10
- power save off just before the host wakeup indication: phone reset
- Android settings, one at a time, each crashed on the 1st cycle: PS inactivity
  time 200 ms; listen interval 3; both
- WMI_WOW_FLAG_DO_HTC_WAKEUP (0x8): modem crash, then CPU hard lockup (reset)
- 1 s pause before WoW enable: crashed on the 1st cycle
- Bluetooth rfkilled (2.4 GHz coexistence): reset on the 2nd cycle
- QPower (STA PS param 6, which Android sets and ath10k never does) =1 at WoW
  enter: reset on the 1st cycle; =0: crash on the 2nd cycle
- traced crash cycles: the firmware answers the host wakeup indication (wake
  reason, credit back), the first data frame after it gets no completion, and
  the modem watchdog fires 0.78 s after the indication. NetworkManager's
  resume scan is a victim, not the cause (one crash came before any scan).
- modem coredump (remoteproc1/coredump=enabled): 2 of 2 attempts reset the
  phone with no dump saved (recovery stalled before "stopped remote
  processor", then a second modem crash or a CPU hard lockup). Do not retry.
- firmware log (QMI enablefwlog=1 + WMI dbglog, as Android's gEnablefwlog=1
  and hdd_set_fw_log_params do): no crash in 10+10+17 cycles, BUT every
  suspend then ends ~0.2 s after WoW enable (wake reason unspecified, log
  events arriving) with no aosd/cxsd sleep, so it only avoids the bug by not
  sleeping, like power save off. Log mode 1 without dbglog config: crash on
  the 1st cycle. Errors-only log during WoW: still 0.2 s sleeps. Candidate
  diff: out/suspend/fwlog-candidate.diff. Not a fix.
- MacSpoof dual mode (two station vdevs): the firmware has no multi-vif power
  save, ath10k turns PS off ("refusing to enable ps ... not supported by fw"),
  so the crash cannot happen, and deep sleep is not reached either.
- a ring buffer allocated (vzalloc) from the WMI event path, with the firmware
  log on from boot, boot-looped the phone (fixed by allocating at attach);
  allocate only in process context.
- not tried: newer qcacld WoW flags (SYSTEM_SUSPEND, MOD_DTIM; not in the
  android-10.0.0_r0.74 headers), ARP/NS offload, a modem coredump, 5 GHz

Lesson: when a crash follows resume by a fixed time, delay one step by seconds
and see whether the crash moves with it.

Still open: a suspend (or second modem crash) while the modem is recovering can
hang the SoC. The fix removes the known first crash, not that weakness.
Check test results for all expected tests and the boot list, not only the
summary: a run cut short by a reset still prints a summary without them.

## Camera reopen hang: partly fixed in kernel r15, still open (2026-11-28)

Symptom: reopening a camera soon after a capture could give no frames; sometimes all cameras
stayed broken, once with ~550000 VFE interrupts. Gaps of 1 s or more usually hid it.
Found with per-stream dumps of VFE and CSID status:
- `csid_set_stream()` only programmed the CSID while `need_vc_update` was set, which stream on
  clears: the CSID was never stopped. Its reset keeps the registers (patch 0017).
- `video_stop_streaming()` stopped the VFE first, while the sensor was still sending (0018).
- VFE 17x unmasked every IRQ_STATUS_1 bit; bit 2 stormed on a starved stream. The RDI SOF
  bits were also wrong (0019).
- A failed stream start (front sensor CCI timeout) left VFE/CSID/CSIPHY running, which broke
  the next captures (0020).
Testing trap: reloading qcom_camss by hand leaves acb3000.isp runtime active, so the camera
power domain never cycles. Judge only a module loaded at boot (install it, reboot).
A failed capture had the CSID counting packets while the VFE write master got nothing.
Still open: a rare CCI I2C timeout at stream start (that one capture fails, the next works).
`devtools/camera-reopen.sh` is the stress test.

NOT fixed: with no gap between captures, a stuck state still starts at random and lasts as long
as captures keep coming (r15 fresh boot 24/24; after a full suite, one good round, then all fail;
it cleared during a pause). With 2 s gaps: 27/27. Deep CPU idle on or off made no difference.
The same r14 kernel with the new module passed 15/15 after a suite, too few runs to compare.
Likely still state in titan_top, which the CCI's 1 s autosuspend keeps powered (inference).
Checked and ruled out: camcc PLLs after suspend (they read 0 only while camcc is unpowered).
Which of 0017-0019 matter for the hang is not proven: the dumps that led to them were taken
after a hand reload. They fix real driver errors. During the old driver's run the modem firmware
crashed once at 234 s and the phone reset while recovering it; cause not found.

## GPU score halved: the menu idle governor (2026-11-28)

glmark2 gave ~250 or ~540 on the same image. With the CPUs at `performance`, or with deep CPU
idle disabled, it gave ~500-530: `menu` chose cpu-sleep (4 ms residency) wrongly 80-90% of
the time between frames. `teo` (kernel r15) gives 685-716, above the 534 baseline, and deep
sleep still works. This also explains the earlier "two score levels".

## Not registering on its own: network selection was left on manual (2026-11-28)

SIM and carrier-profile fixes were fine (primary GW session opened, radio online), but
`qmicli --nas-get-system-selection-preference` said "manual" (left by the manual-selection
experiments of 11-27, stored in the modem). NAS then stays in power-save, not-registered.
`mmcli -m any --3gpp-register-home` sets automatic; it survived a reboot and the phone
registered on simplytel by itself. Service domain is still cs-only and packet service
detached: mobile data is untested.


## Mobile data works (2026-11-28, kernel patch 0021)

1. Modem NAS service domain was "cs-only": no packet attach, no LTE.
   `devtools/modem/nas-domain.py cs-ps` (qmicli cannot set it); kept across reboots.
   Now packaged as ModemManager patch 0102 (qcom-soc plugin): when enabling, a CS-only
   preference is switched to CS+PS permanently (logs "service domain preference changed
   from CS only to CS+PS"). Tested: set cs-only, restart MM, LTE data back in 65 s. The
   result also shows in MM's standard field (`mmcli -m any`: UE mode of operation csps-1).
   Manual installs of a test MM: copy files one by one; `sudo cp -a ./. /` from a user-owned
   unpack chowned / and /etc to the user and broke sudo (recovered with polkit:
   `systemd-run --wait --pty` over `ssh -t`, typing the password).
2. No NetworkManager gsm profile existed (create it in Settings > Mobile Network, which
   ties it to the SIM with gsm.sim-id). GNOME Settings bug (51.1, still in main): the first
   APN pick adds the connection, then the switch's save edits GNOME's local draft and
   commits the unchanged saved one, so autoconnect stays off: data connects once, the
   switch reads off when reopened, nothing after a reboot. Fixed by
   gnome-control-center-0100 (drop the draft after the add), built via patch-modem.py.
   APN on simplytel (262-02): `internet`, the same as
   the LTE attach bearer. `web.vodafone.de` fails with "multiple PDN connection to same APN
   not allowed".
3. Kernel Oops on the first connect (napi_enable <- gsi_channel_start <- ipa_open), also with
   CI's matched r15: ipa_data-v4.1.c had AP_MODEM_TX channel/endpoint swapped (2/3, Qualcomm's
   table: endpoint 2, channel 3). Endpoint 3 collided with the modem's MODEM_AP_TX.
   Release v2026.11.28.2 (r15) still has this bug: with an autoconnect gsm profile it crashes.
4. Result: ping, DNS and Tailscale over LTE alone work. postmarketOS puts gsm routes in table
   1430 (50-wwan-policy.conf); with Wi-Fi off the default route is in the main table. A Wi-Fi
   without internet (captive portal) stays preferred, so turn Wi-Fi off to rely on mobile data.

Debugging aid: `sysctl kernel.panic_on_oops=1 kernel.panic=10` before a risky step makes an
Oops reboot the phone instead of hanging it.

- Flashed r15, same day: after one suite suspend the modem firmware watchdog fired 0.3 s after
  resume with Wi-Fi standby off, and ath10k could not restart (1 of 3 sleep runs).


## Voice calls work (2026-11-28, kernel patches 0023-0040, q6voiced patch, device r11)

The modem places 2G/3G calls through ModemManager and Calls; the audio runs modem -> ADSP voice
services (MVM/CVS/CVP over APR) -> AFE ports. What it took:

1. **Driver: the sdm845-mainline voice series, not msm8916's.** msm8916-mainline's q6voice (CS-Voice
   path) loads and the ADSP accepts every command, but no audio flows: on msm8916 voice runs in the
   modem DSP, on SM8150 in the ADSP with CVD 2.3, which needs the VoiceMMode1 path, the CVD 2.3
   init sequence and topology IDs. Taken from the Surface Duo port (same SoC; github.com/Macieqowski/
   Linux-duo series 0056-0071 + 0080, MAINTAINERS hunk dropped), plus a dt-bindings header
   (CS_VOICE 0, VOICEMMODE1 1).
2. **DT:** apr-service@9/a/b (q6mvm with dais { dai@1 }, q6cvs, q6cvp) and a VoiceMMode1 link
   (hw:0,2). The shipped DTB was built from another tree, so the nodes are added to it by
   `devtools/kbuild/dtb-add-voice.py` (decompile, insert, recompile; nothing else changes).
3. **UCM "Voice Call" verb** (callaudiod switches PulseAudio to it; the card is PulseAudio's, not
   PipeWire's): earpiece = right CS35L41 on SEC_MI2S_RX (left muted), mics = WCD934x SLIMBUS_0_TX,
   `VoiceMMode1 TX Topology` = 0x10F70 (NONE: echo/noise suppression needs ACDB calibration).
   Devices must name the media PCMs (hw:0,0/0,1) and keep the media mixers on, or the profile is
   dropped when probed. PulseAudio reads UCM at start: `pulseaudio -k` after changing it.
   Each device clears the other voice RX route first: q6voice keeps one RX port, but a route
   disconnects in DAPM only when its own control is written 0 (a stale SLIMBUS_0_RX route made
   the ADSP start AFE port 0x4000 and fail, error 9).
4. **Uplink: start the capture PCM.** q6voiced only prepared the voice PCMs; the downlink works
   that way, but the WCD934x enables its SLIMbus TX channels only on trigger start, so the far end
   heard nothing. q6voiced-0100 starts the capture PCM (playback cannot start without data, -EPIPE,
   and does not need to). Built with the cellular patches (patch-modem.py, CI).
   Opening the voice PCM mid-call gives no audio: it has to be opened as the call is set up.
5. Not done: VoLTE (the modem's IMS service refuses clients; carrier profile), Wi-Fi calling
   (needs an ePDG/IPsec client on Linux), speakerphone and headset tested only as UCM devices.

Brightness (same day, kernel patch 0022): level 1 of 4095 looks black and GNOME's automatic
brightness goes there in a dark room, so the screen seemed not to turn on. The panel driver maps
1..4095 onto 24..4095 (24 = darkest level judged usable in a dark room).


## FIXED: Wi-Fi stayed dead after a modem restart (2026-11-29, kernel r17 patch 0041)

- Reproducer (deterministic): `rfkill block wlan`, `echo 1 > .../remoteproc1/crash`, unblock. Wi-Fi was dead until
  reboot. Test: `devtools/modem/wifi-ssr-test.sh` (phone, root).
- Cause 1: a crash with the interface down left ATH10K_SNOC_FLAG_RECOVERY set; hif_start then assumed the CE
  interrupts were still enabled and never enabled them (HTT "Service connect timeout"). The driver now tracks the real
  IRQ state and only runs recovery if the device was running.
- Cause 2: a start under ~5 s after the modem restart got "config request rejected: 90"; power-up now waits for
  firmware-ready. First attempt without cause 1's recovery condition failed: the queued recovery sets CRASH_FLUSH
  under a start in progress (WMI timeouts).
- Verified by injection (on 2/4/12 s after the crash, 2 crashes with Wi-Fi up, plain off/on). Not yet seen against
  a spontaneous crash. `devtools/modem/install-snoc.sh` builds and installs just this module.

## OPEN: crashes right after resume (2026-11-29, kernel r16)

- Modem watchdog 0.35-0.45 s after "PM: suspend exit". It also fired 5 s BEFORE a delayed Wi-Fi unblock, so turning
  Wi-Fi on is not the trigger.
- UFS stops completing requests (hibern8 enter/exit timeout, or doorbell never clears); ufshcd_err_handler hangs in
  disable_irq (waiting for the threaded IRQ handler; why is unknown). Also happened with Wi-Fi blocked and the sleep
  hook disabled (cycle 40). `devtools/modem/rfkill-idle-loop.sh` (Wi-Fi off/on, no suspend): 30/30 clean.
- RAM boot with the cluster domain-idle-state removed from the DTB: modem watchdog on cycle 6, recovery never
  finished, hard LOCKUP of a CPU 80 s later (so a second suspend is not needed to hang). Whether aosd was reached in
  that boot was not measured. Removing cluster sleep did not help.
- cpuidle state1 disabled on all CPUs: the phone reset silently during the one suspend tried.
- apps_rsc already has the cluster power domain. v7.0.1-7.0.14 changelogs: no UFS host-driver fix by subject.
  CONFIG_PM_DEBUG (pm_test) and CONFIG_PM_QOS_CPU_SYSTEM_WAKEUP are off.
- Later the same day, flashed kernel + stock hook + patch 0041: 150/150 (8 s) and 100/100 (15 s) clean. The 15 s
  timing had crashed on cycle 17 before. Cause of the change unknown; NOT evidence of a fix.
- Next: when it reproduces again, a kernel with CONFIG_PM_DEBUG to split device suspend from SoC sleep (pm_test).
- For unattended tests set kernel.panic=10 and *_panic=1, so a hang reboots (the loop does this).
- `systemd-sleep` run from an ssh session freezes that session: use systemd-run. musl has no sched_setscheduler.

## VoLTE and Wi-Fi calling (2026-11-29)

- Network (262-02) reports "IMS voice support: yes" on LTE. Modem: voice domain preference cs-preferred, no IMS
  QMI control services (18/31/32/33) on QRTR, no PDC carrier config, one 3GPP profile with an empty APN.
- Tested `81voltd` 1.2.0-r1: it publishes IMS data service (QMI 770), but the modem sent no request (reboot with it
  enabled, then a restart with the modem up). Removed again. At boot it logs "ModemManager QRTR modem not detected
  on startup" (starts before the modem); its strings say it defers.
- Missing (inferred): IMS enabled in the modem (carrier MBN or LG's EFS settings), ims-preferred voice domain; then
  81voltd packaging, and testing call audio over IMS. Both modem changes are persistent: back up EFS and ask first.
- No on-device Wi-Fi calling (ePDG/IMS client) found.

## VoWiFi: IMS registration works over Wi-Fi (2026-11-29)

- 1&1 (home PLMN 262-23, IMS domain from the ISIM) accepts the G8x: ePDG
  `epdg.epc.mnc023.mcc262.pub.3gppnetwork.org`, SWu IKEv2 with EAP-AKA using the
  SIM over QRTR, then SIP REGISTER with sec-agree: 200 OK, reg-event NOTIFY.
- Software: ims-go v0.1.4 (GPL-3.0, userspace IKE/ESP/IP stack, no TUN, no root
  needed). It ships no carrier profiles: `devtools/vowifi/ims.json` has the three
  settings 262-23 needs (integrity, encryption, IPsec mode); wfc.json is `[]`
  (no TS.43 entitlement step). It only switches SIM slots if slot 1 is inactive.
- Test calls with a first one-shot tool: an outgoing call (2026-11-29) was clear
  both ways (AMR-WB, ~84 s). The user confirmed this call, made with that tool,
  not from the Calls app.
- In the Calls app (`unit/vowifi/`, tweaks r39, off unless VOWIFI=1): a bridge on
  127.0.0.1:5060 is a SIP registrar and B2BUA for Calls' own SIP provider
  (G.722 <-> AMR-WB/AMR/PCMU; `g722.go` is bit-exact with ffmpeg). Calls itself is
  not modified and the mobile (mm) provider stays. No call through Calls over
  Wi-Fi has been confirmed yet, in either direction. No DTMF. Emergency numbers
  are refused on this line. Build/test alone: `devtools/vowifi/build.sh`.
- What GNOME Calls 51 / sofia-sip needed:
  - Calls sends to 127.0.0.1 from the phone's Wi-Fi address: accept any own address.
  - After REGISTER it sends OPTIONS to its own AOR without a port (so the bridge
    must use 5060) and expects the proxy to deliver it back to itself.
  - The 200 to REGISTER must echo the Contact unchanged, or it never refreshes and
    the account drops after the expiry. With both, it refreshes every 150 s.
  - With auto-login the login keyring is locked: the service puts the local
    password in the secret service's `session` collection at each start.
  - `auto-use-default-origins` true always dials on the first line (mobile). The
    setup sets it to false, which shows a line menu in the dial pad.
- Sleep: systemd freezes user services before system-sleep hooks, so
  `nura-vowifi-sleep` holds a logind delay inhibitor and signals the bridge
  (SIGUSR1 sign out, SIGUSR2 sign in). Not tested with a real suspend;
  NetworkManager takes Wi-Fi down at the same time, so sign-out is best effort.
- A mobile call on r17 (10:38) logged `q6voiced: Failed to open tx: Invalid
  argument` and wcd934x TX underflows; the user reported incoming audio missing.
  OPEN, cause unknown.
- Go's purego makes a dynamic binary: link with
  `-ldflags="-I /lib/ld-musl-aarch64.so.1"`.
- ims-go debug logs contain IMSI, number and IMEI (also dashed, in
  `urn:gsma:imei:`). Keep logs on the phone, mode 600, redact before sharing.
- DNS for *.3gppnetwork.org failed from the Mac's resolver; the phone resolved it.
- LG's Android uses its own strongSwan build for the ePDG plus a proprietary SIM
  AKA library; its IMS stack is proprietary, so nothing of it is ported.

## GPS and location (2026-11-29)

- GNOME Location Services was off. With it on, GeoClue (default BeaconDB) answers
  in 0.5-1.5 s ("3GPP + WiFi") but only with about 1.4 km accuracy at the test
  place.
- ModemManager cannot load XTRA assistance data. ROOT CAUSE: this modem sends the
  QMI LOC *indication before the response* (seen for Get Server 0x43 and Get
  Predicted Orbits Data Source 0x36 in `--log-level=DEBUG --log-file=`).
  mm-shared-qmi.c evidently starts listening only after the response (inferred from
  the log and the timeout; source not yet read), so it logs "Failed to receive
  indication ..." and reports XTRA unsupported (SUPL server too). Fix: connect
  the indication handler before sending, in every LOC request (check the data
  injection too). qmicli gets both answers.
- The earlier XTRA data (2026-11-06, 7 days) was stale; after GPS was enabled the
  modem reports none. A ModemManager drop-in sorts after `debug.conf`: name
  temporary overrides `zz-*.conf`.
- A satellite fix has not been tested.

### Tweaks r39 on the phone (2026-11-29)

- Installed from a local build (`sh tweaks/build-apk.sh`, local key, so
  --allow-untrusted; not published; `nura-update` uses `apk upgrade -a`, which
  should put the published r38 back). Checked: switch on/off (off leaves no
  account or secret), logind inhibitor, SIGUSR1/SIGUSR2 sign out / in, still
  signed in after 3 min, starts after a reboot. Not checked: a real suspend with
  the helper, the top-bar icon (needs a new login), any call from Calls.
- The installed r39 bridge failed 3 times after boot until the modem reported the
  IMEI; the wrapper now waits for it (in the source, not yet in a built apk).
- If a build fails with "libqmi ... I/O error", the `nura-apkcache` docker volume
  holds an older apk of the same version: delete the patched packages from it.

## LEAD: the resume crash and the IPA interrupt thread (2026-11-29, r17)

tests/run.sh reached its suspend test and the phone reset
(/var/lib/systemd/pstore/console-ramoops-0):
- UFS `pwr ctrl cmd 0x17 ... completion timeout`, hibern8 enter -110, 1
  outstanding request.
- 28 s later: watchdog pretimeout panic; CPU0 was in `irq/191-ipa`,
  `ipa_interrupt_process` <- `ipa_isr_thread`.
- HYPOTHESIS (one sample, not proven): `ipa_isr_thread` loops
  `while (pending & enabled)` with no bound. If an enabled bit stays set (or the
  registers read all-ones while IPA is not clocked), this SCHED_FIFO thread spins
  on CPU0. The threaded UFS interrupt is also SCHED_FIFO on CPU0 and would never
  run: UFS "stops completing requests", and the watchdog is not petted.
- To test: log pending/enabled and bail out with a WARN after N passes
  (diagnostic, not a fix), reproduce with the suspend loop on a RAM boot, then
  fix why the bit does not clear.

## FIXED: GPS assistance data (XTRA) loads (2026-11-29, tweaks r40)

- Patch `modemmanager-0103-qmi-loc-early-indication.diff`: catch each LOC
  indication from before the request is sent (7 requests had the race). On the
  phone: XTRA "supported", SUPL server read, no more lost-indication warnings;
  injection of 48607 bytes moved the validity from 2026-11-06 (expired) to
  2026-11-29 for 168 h. `nura-gps-assist` (daily timer, GPS_ASSIST=1) does this.
  MM answers the modem's time-injection request once assistance is detected
  (from the source; not observed). A satellite fix and its speed are NOT tested.
- With Location Services on, GeoClue enables A-GPS MSB, which uses the modem's
  SUPL server (supl.google.com:7275).

## Private modem programs in nura-g8x-tweaks (r40)

- libqmi, ModemManager and q6voiced are built into /usr/lib/nura-g8x and run
  through service drop-ins; the system packages stay installed and update freely
  (D-Bus policy, udev rules, mmcli, qmicli come from them; the private qmicli
  with PDC Get/Set Feature is /usr/lib/nura-g8x/bin/qmicli). No more version
  pins. Only gnome-control-center is still rebuilt (patch-modem.py).
- The private copies get no upstream fixes until we move them (upstream-check
  warns when Alpine's commits differ).
- Build traps: new patches must be named .diff (default_prepare applies
  *.patch); ModemManager needs libqmi's *installed* pkg-config file (staging dir,
  prefix rewritten), -Dsystemdsystemunitdir=no and --sharedstatedir=/var/lib.
- Alpine's distfiles mirror serves the sources (checksums match Alpine's).
- Verified: private paths in /proc/<pid>/maps, LTE reconnects, RAM boot with
  r40: 64 PASS, 10 SKIP, 2 expected WARN (sleep tests run separately). A call
  with the private q6voiced has NOT been made.
- FIXED in r41: the Calls daemon did not start at login (flashed boot too).
  Its autostart entry has X-GNOME-HiddenUnderSystemd=true, so gnome-session
  (999951.0) skips it, while xdg-desktop-autostart.target, which holds the
  generated systemd unit, stays inactive (no installed user unit we found
  references it; inferred cause). unit/calls adds Wants= for that one unit to
  gnome-session.target, plus Restart=on-failure. Verified after a reboot: Calls
  running without a manual start, Wi-Fi calling ready. Chatty's daemon has the
  same flag but was running.

## IPA TX_SUSPEND interrupt re-asserts (2026-11-29, diagnostic module)

- Branch nura-7.0-ipa-diag (a78cdea, do not ship) counts passes of the
  `ipa_isr_thread` loop. On a normal (awake) boot it hit 1000 passes twice
  (288 s and 308 s uptime): status 0x00814180, enabled 0x0000400c, so the stuck
  bit is 14, IPA_IRQ_TX_SUSPEND. Both cleared before 10000 passes.
- Then 20 x 15 s suspend cycles (ssr-resume-loop.sh): no crash, no modem
  crash, no further "irq diag" lines, Wi-Fi back in 8 s every time.
- So the unbounded loop can spin, but this does not show it causes the resume
  reset. Next: log IRQ_SUSPEND_INFO and the final pass count (unverified ideas:
  wrong SUSPEND_CLR offset for IPA v4.1, or the source re-asserting until the
  endpoint resumes). The original ipa.ko.zst is restored on the phone.

## Battery stuck above the charge limit (2026-11-29, kernel r18 patch 0042)

- 94% with a 50-60% limit: hold mode keeps the USB input on, so nothing brought
  a battery back down once above the limit. How it got there is NOT known (test
  logs show a slow rise, 84% on 11-27 to 94% on 11-29).
- Fix: qcom_smbx has charge_behaviour; qcom_fg requests force-discharge (input
  suspended) when capacity > end+1, until capacity <= end, then holds. While
  draining the charger reads online=0 (UPower OnBattery stayed false).
- Tests: power/charge_level fails if above the limit and not draining;
  charge_limit no longer tries charging unless below the user's limit.
- Startup: the limit is applied about 14 s after kernel start; charging is
  allowed until then (small per boot). Shutdown also re-enables charging.
  Charging while off or in fastboot has not been measured.
- RAM boot (#19, non-sleep groups): 64 PASS, 10 SKIP, 2 expected WARN, 1 FAIL:
  geoclue.service hit its 90 s start timeout during boot; a later start
  succeeded at once (cause unknown). Not flashed; sleep not tested; a drain all
  the way to 60% has not been observed.

## SAFETY: PM8150B charger programmed on the wrong scale (2026-11-29, patch 0043)

- qcom_smbx used the SMB2 float scale (3.4875 V + 7.5 mV) on the PM8150B
  (vendor smb5_pm8150b_params: 3.600 V + 10 mV). The 4.2 V setting wrote 0x60 =
  4.56 V (read from the register); the probe's design-maximum write asked for
  about 4.8 V on a 4.4 V battery. Current limits (charge, USB input) were 2x.
  Every release up to v2026.11.29.1 has this.
- A 20 s one-time full charge test BEFORE the fix ran with the maximum setting;
  the gauge read 4.47 V. Check register scales before raising any voltage.
- Fixed: 0x3c = 4.20 V, 0x14 = 1000 mA, full charge 4.40 V at about 0.98 A.
  The driver reports constant_charge_voltage (read back); power/charge_voltage
  fails without it, and nura-charge refuses full charge without it.
- Likely (not proven) why the battery sat far above 4.2 V resting.

## Charge notification, on-phone tests, OTA (tweaks r42-r45)

- nura-charge (root) + nura-charge-notify (user): status notification with
  "Charge to 100 % once" / "Return to limit". Full session ends on unplug,
  reboot or service stop. Verified by command: apply, restore, restore on
  service restart. NOT verified: notification look/buttons, unplug, hold at 100.
- LG G8x Tweaks > Diagnostics > Hardware test: pkexec nura-hwtest (no suspend
  tests), redacted output, the app saves to Documents/G8x test results.
  Verified: runner and report on the phone, app opens. NOT verified: Run button
  with the password dialog, saving from the UI, the look.
- Fingerprint tests time out while the lock screen waits for a finger: now SKIP.
- nura-update: battery check used a path that does not exist; package list was
  stale; packages installed from a file stay pinned in world (now released).
- Simulated `apk upgrade` on 2026-11-29: 222 upgrades, 1 new, no conflicts.
  Not performed. A postmarketos-initramfs upgrade rebuilds boot.img, which
  nura-boot-update flashes without a boot test or automatic rollback.
- Off-mode charging screen: no earlier work found in this repo, history or
  session logs; not built.

## Charging screen while off (2026-11-29, tweaks r47)

- The LG ABL appends androidboot.mode=chargerlogo for a cold boot caused by a
  charger (strings in abl_b: "Device will boot into off mode charging mode");
  none of 110 saved boots had it (all warm resets).
- postmarketOS's charging-sdl (the earlier attempt) only drew a battery for 5 s.
- unit/offcharge: a systemd generator selects nura-offcharge.target; a Python
  program draws on /dev/fb0. FailureAction=reboot = normal boot.
- Traps: the target needs systemd-user-sessions (else PAM refuses SSH,
  /run/nologin); nura-keys (kernel filter) takes the Assistant key and sends
  KEY_POWER from its own input device, so read it and inhibit logind's
  handle-power-key; no SuccessAction=reboot (it would turn a power-off into a
  restart).
- Tested with repack-ci-ram.py --charger: screen (read back from fb0), blanking,
  limit applied, short press wakes, 3 s hold starts a normal boot. NOT tested: a
  real cold plug, unplug / replug.

## Flashing a local kernel: replace /boot/vmlinuz too (2026-11-29)

- Writing boot.img (partition and /boot) is not enough: any apk run that calls
  mkinitfs rebuilds /boot/boot.img from the PACKAGED /boot/vmlinuz, and
  nura-boot-update flashes it. Installing tweaks r48 put the r17 kernel (with
  the charger bug) back. Replacing /boot/vmlinuz with the tested Image.gz and
  running mkinitfs gave a boot.img identical to the tested one. The phone's
  package database still says r17 until the r18 package is installed.
- nura-keys with power_hold_ms=0 is a plain power key (taps of 0.08 s register
  with their real length). Default from tweaks r48. The button is one on/off
  switch in the device tree (gpio-keys), so there is no half press.

## Charging screen did not appear after a real power off (fixed, tweaks r49)

- Power off with the cable in: the PMIC starts the phone again, but the LG ABL
  added NO androidboot.mode flag; only pon_reason=ON:HR(CBL) differs from a
  restart, ON:HR(HR) (1 CBL boot = the power off, 27 HR = restarts). The RAM
  test that added the flag by hand could not catch this. The generator now
  accepts either. The ABL's own charge graphic shows briefly before Linux
  (inferred from what the user saw).
- Verified with `systemctl poweroff`: back in 40 s in nura-offcharge.target.
- Also: unplug logic now waits until the USB-C partner has been seen once.

## Release v2026.11.29.4 verified and flashed (2026-11-29)

- CI packages installed from the published repository (NURA_BOOT_UPDATE=0 while
  testing), RAM boot of the phone-built boot.img: 68 PASS, 10 SKIP, 2 expected
  WARN (sleep not run). Flashed; boot_b matches /boot/boot.img, 4.20 V.
- The charging screen was left by physically holding a side key ("side key
  held" in the journal). Unplug and replug are still untested.
- `apk add -u <our packages>` would pull ~60 unrelated upgrades;
  `apk add "linux-nura-lg-mh2lm>=7.0.0-r18"` changes only the kernel.


## CAUSE FOUND: the endless IPA interrupt loop (2026-12-29, awake tests only)

- LG's IPA driver (`ipa3_process_interrupts`, SM8150) has a comment about our exact symptom: because of "the suspend
  interrupt HW bug" the enable register must be read again on each pass, "otherwise the while is endless". It masks
  TX_SUSPEND for 5 ms each time it fires. The mainline driver has no such workaround and reads the enabled mask once.
- Our hand-made v4.1 data also set `backward_compat` to 0; LG writes 0x39 to that register (BCR) on v4.0/v4.1, and
  mainline's own v4.1 support (December 2026) has the same bits. The offsets of the SUSPEND registers are fine, so
  that earlier idea is out. research_notes/fix-ipa.md is wrong that no SUSPEND interrupt is involved on v4.0+.
- This explains the CPU stuck in `irq/191-ipa`. That it also causes the UFS timeouts and the resume resets is still
  an inference; the modem firmware watchdog is a separate problem.
- Measured from RAM boots: unfixed, up to 1314 passes for one interrupt (22585 for 136); with the BCR value alone, always
  1. The missing BCR value is the cause; the masking is only a safeguard. Sleep is not tested yet.
- Patches and test plan: plans/kernel-r19/.
- Lesson: a single-module `make drivers/.../x.ko` can leave the old .ko in place while its error is filtered out. Compare
  hashes and look for a string of the new code before testing. A RAM boot loads modules from the phone, not the image;
  an `install` line in modprobe.d that checks for nura.testwd swaps a module for test boots only.
- Lesson: when mainline lacks a chip version, compare every register the vendor driver writes, not only the tables,
  and search the vendor source for "WA", "workaround" and "HW bug" near the failing function.

## The weekly upstream check was broken (2026-12-29)

- It failed from 2026-11-23 on; since 2026-11-30 at least because libfprint left pmaports (earlier runs not checked); the version now comes from Alpine's aports.
- Its libcamera step compared the literal text `9999$_pkgver`, so it could never fail. It now expands the version.
- Lesson: test a check with an input that must fail, not only with one that passes.

## What survived the loss of `out/` (2026-12-29)

- `out/` disappeared from the Mac between 2026-11-29 and 2026-12-29, cause unknown. Gone with it: the phone's SSH key
  (`out/sshkey/g8x`), release and RAM-test images, and the prepared upstream series (`out/upstream`).
- Safe on the external drive: `/Volumes/Data/nura-out/backup` (106 firmware partitions) and `/Volumes/NuraBuild` (kernel
  tree, build directories, ccache). The scripts in `out/probes` and `out/camtools` are in git.
- The backup was verified again: all 106 images match `phone.sums`. `mac.sums` is stale for sdf20 and sdf23, which
  were read again after that list was made; use `phone.sums`.
- Lesson: files that cannot be regenerated do not belong only in an ignored build folder.

## SOLVED: modem crash after resume = genpd switching the modem's `mss` supply (2026-12-29, patch 0049)

`genpd_resume_noirq` powers on every domain with devices, used or not, and drops the unused ones when resume completes. For the
modem's proxy domains (`qcom_q6v5_pas`, only needed while it starts) that means RPMh writes to `mss.lvl` while the modem runs, and
the modem dies 0.3-0.8 s later. Fix: `dev_pm_syscore_device()` on the attached domain devices. Results: `plans/kernel-r19/README.md`.
- rpmhpd sends a write even if the level did not change, so "vote 0 again" was not a valid "do nothing" test: it still crashed and
  wrongly cleared the rails for a while.
- Splitting into two "kept" groups misled too: the culprit was in neither. Testing one group alone ("only") against "none" gave a clear answer.
- `pm_test` (CONFIG_PM_DEBUG) splits a suspend problem into device, late/noirq and SoC stages in a few runs. Use it first next time.

- Final check with the release drivers (`ipa`, `ath10k_snoc`, `qcom_q6v5_pas` modules on the r19 kernel, no debug options): 2 x 100 full
  sleeps of about 11 s, 0 modem crashes, 0 failed suspends. Total with the fix: 340 cycles. Idle CPU 2.1 % (30 s, once); the
  6.8 % seen earlier did not come back. Suite: 55 pass, 3 fail (battery 62 % against the 60 % limit; front and wide camera).
- Cameras are not a regression of 0049: `devtools/camera-reopen.sh` on fresh boots 0 bad of 144 captures with it, 1 of about 90 on r18
  (one r18 run stopped after 6 of 24 rounds, reason unknown). After 10 sleeps: 0 of 72, then 8 of 30, all three cameras. That is
  the known open hang after sleep.
- Sound card missing in 1 of 50 logged test boots (SLIMbus start race, open).
- `nura-wifi-sleep retry` (tweaks r50): after a modem crash the Wi-Fi radio is reset as soon as the modem is back. Two timed
  recoveries: 8 s and 12 s (13 s with the first version). It never had to act in the 100 cycles checked.

How it was narrowed down (same day):

Fresh RAM boot per run, stop at the first modem crash, at most 20 cycles of 6 s (`out/r19/ab/`, git-ignored).

| Condition | Result |
|---|---|
| normal sleep, radio on | crash at cycle 1, 1, 1, 1, 10; one run lost contact in cycle 11, one with a GPU hang and CPU lockup before any result |
| Wi-Fi off | crash at cycle 1, 1 |
| r18 `ipa` and `ath10k_snoc` | crash at cycle 2, 6 (so not caused by patches 0044-0048) |
| radio on, data connection down | crash at cycle 5 |
| radio off (`nmcli radio wwan off`) | 20 + 20 clean |
| `pm_test=devices` (devices suspended 5 s, no late/noirq phase, no CPU sleep), radio on | 20 + 20 + 20 clean |
| `ipa` not loaded | 20 clean, but ModemManager then has no modem, so the radio was probably off: proves nothing |

- `pm_test=platform` (adds the late/noirq device phase, CPUs stay on): crash at cycle 3, 3, 1, 3, 1, 1, 1 and two resets.
  So the trigger is in late/noirq suspend or its resume; SoC/CPU deep sleep is not needed.
- Ruled out by trace or test: smp2p (no message in any traced cycle); the rail pulse genpd makes on resume (cx, mx, mss,
  lcx, lmx 0 > lowest > 0 because `genpd_resume_noirq` powers on unused domains): with it "skipped", 3 of 3 runs still failed
  (WRONG conclusion, see above: the skip still wrote 0 to `mss`).
- The modem dies 0.9-1.3 s after noirq resume, not during sleep.
- The IPA loop fix (0044) does not cure this crash. A dead GSI (`GSI status 0x0`) follows the modem crash, it is not the cause.
- 0047 + 0048 fixed the hangs seen with forced crashes (25/25), but a natural crash still ended in a hard LOCKUP of CPU7
  after modem recovery (four times by now). With step markers in `ipa_modem_crashed()`: the handler completes, so it is not the
  place that hangs. In the two marked cases UFS then stops answering (`pwr ctrl cmd 0x18 ... completion timeout`) and a
  CPU locks up. Modem, UFS and GPU failing together after one resume suggests a shared cause. Open.
- Reboot freeze: trace shows `kernel_restart` > `platform_shutdown` > `ipa_remove` > `free_irq` > `__synchronize_irq`
  waiting forever for the IPA interrupt handler (flashed r18). Fits the TX_SUSPEND loop that 0045 fixes (inferred; reboots
  with 0045 not tested yet).
- Test traps: the raw reboot syscall takes the disk offline while programs write ("potential data loss", only journals and
  upower history hit); `devtools/bootloader-reboot.py` now stops the desktop and remounts read-only first. A failed suspend
  (Bluetooth -110 after 11 s) is retried by systemd after the RTC alarm has already fired, so the phone sleeps until a key
  press: tests need a second alarm (`systemd-run --timer-property=WakeSystem=true`).
