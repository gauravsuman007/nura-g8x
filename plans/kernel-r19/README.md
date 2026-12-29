# Kernel r19 candidates (2026-12-29): tested from RAM, in the package (pkgrel 19), NOT FLASHED OR RELEASED YET

**0049 is the fix for the modem crash after wake-up.** 0047 and 0048 only make a crash survivable.
Patches are on top of r18 (0001-0043), numbered to follow it. In the build tree they are branch `nura-7.0-r19`
(on `nura-7.0`, which is unchanged); `devtools/kbuild/build.sh` builds whichever branch is checked out.

| Patch | Why |
|---|---|
| 0044 IPA v4.1 compatibility bits | Our data wrote 0 to the BCR register. LG's driver writes 0x39 on v4.0/v4.1; mainline's own v4.1 data (294cb48bac47, merged December 2026) has the same four bits. |
| 0045 mask TX_SUSPEND after it fires | `ipa_isr_thread` could loop forever on a stuck bit 14. LG's `ipa_interrupts.c` calls it a hardware bug ("otherwise the while is endless"), masks the interrupt for 5 ms and re-reads the enable register. |
| 0046 modem TX queue stall | Backport of mainline 3cbfd627ee72: mobile data could go dead after a runtime resume until a restart. |
| 0047 ath10k: don't wait for a crashed modem | A Wi-Fi start waits up to 30 s for the firmware with RTNL held; the modem recovery (IPA's `unregister_netdev`) needs RTNL. Not in mainline. |
| 0048 IPA: halt the modem's GSI channels | An IPA command after a modem crash could wait forever. LG halts these channels in BEFORE_SHUTDOWN on v4.0+. Not in mainline. |
| 0049 remoteproc: leave the proxy power domains alone in sleep | genpd switches unused domains on and off again in every resume; writing the modem's own supply (`mss`) while it runs crashes the modem. Not in our 7.0 base; newer mainline not checked. |

## Results on the phone (RAM boots, mobile data pings every 8 s)

| Driver | interrupts / suspend passes at about 195 s | most passes for one interrupt |
|---|---|---|
| r18 (unfixed) | 60 / 10234 | 1233 (1314 after 384 s) |
| 0044 only | 17 / 16 | 1 |
| 0044 + 0045 + 0046 | 16 / 15 | 1 |

So 0044 is the fix; 0045 is a safeguard (LG's driver has both) and was not needed in these runs.

## Modem crash recovery (0047, 0048)

Forced modem crash (debugfs) while a Wi-Fi start waits for the modem (test build that drops one config request):

| ath10k | IPA | Result |
|---|---|---|
| unfixed | 0044-0046 | recovery waited 30 s for RTNL, then hung in `gsi_trans_commit_wait` |
| 0047 | 0044-0046 | crash 1 fine, 2 followed by a modem GSI assert, then hung |
| 0047 | r18 | 4 fine, hung at 5 (so the hang is older than 0044-0046) |
| 0047 | 0044-0046 + halt AFTER_SHUTDOWN | 8 fine, hung at 9: too late |
| 0047 | 0044-0046 + 0048 (halt before `ipa_modem_stop`) | 25 of 25: modem back within 1 s, Wi-Fi in 7-10 s, mobile data works afterwards |

Dropped: mainline 195f3d74b5de (CCI HALT_ACK). The CCI timeout happened with and without it, and with it the
known "no frames" hang came in 2 of 3 boots (in one of them the test just stopped printing, so that is inferred);
without it, 0 of 2 boots (144 captures, 2 CCI timeouts). Too few runs to call it harmful.
It is kept on branch `nura-7.0-r19-cci`.

## Modem crash after wake-up (0049)

One fresh RAM boot per run, 20 cycles, LTE connected, `pm_test=platform` (`out/r19/ab/`, git-ignored). A test kernel let only the
named power domains switch in the noirq phase:

| Allowed to switch | Result |
|---|---|
| none | 20 + 20 clean |
| gpu / camera / video / UFS+USB+display / CPU cluster (never switched) / cx+mx / lcx+lmx, each alone | 20 clean each |
| cx+mx+mss+lcx+lmx | crash at cycle 2 |
| **mss alone** | **crash at cycle 2, then UFS timeout, CPU lockup, reset** |

With 0049: `pm_test=platform` 20 clean, full sleep 20 + 100 clean and, with the release drivers, 2 x 100 clean (aosd count rose, so the SoC slept), Wi-Fi associated after 100 of
100 wake-ups (median 3.3 s, max 5.9 s), mobile data works afterwards. Without it full sleep usually crashed within 10 cycles.

Not cured, only no longer triggered: after some modem crashes UFS stops answering and a CPU locks up, also with 0047 + 0048.

## Test plan (RAM boot with watchdog)

Built 2026-12-29: `out/kbuild/Image-7.0.gz` (#19). **IPA is a module**: a RAM boot of this image still loads the
phone's installed r18 `ipa.ko`. Install the new one, `out/r19/ipa-final.ko` (keep
the original to restore), or 0044-0046 are not being tested.

1. A/B for 0044: the old diagnostic (a78cdea) counted > 1000 passes at 288 s and 308 s of uptime. Count passes with
   0044 alone, then with 0044 + 0045; with 0045 a pass count above a few is a failure.
2. LTE data up and down, then idle for a few minutes, then data again (0046). Incoming data must still wake the IPA:
   ping the phone's LTE side after 10 s idle, before and after a suspend.
3. Suspend loop: `devtools/modem/ssr-resume-loop.sh`, 150 cycles at 8 s and 100 at 15 s. Clean loops alone prove
   nothing (r17 also passed 250); look at the pass count too.
4. `tests/run.sh`, then add the patches to the package (source, sha512sums, pkgrel 19).

## Other mainline changes worth trying afterwards, one at a time

- CCI (timeout is `i2c-qcom-cci ac4b000.cci: master 0 queue 0 timeout`, wide camera): 0265dfc5d2a8 always enable SCL clock stretching (front camera timeouts).
- IPA: a2684fdc565e + 28180aece46c, DDR read beat limit 120.
- ath10k: eff7ba2cb5 disconnect stations on every firmware restart (Wi-Fi after a modem crash).
- UFS error handler: b52d695d0692 (internal commands stay dispatchable), 3a7e551ae4, 6b9c1f4997.
