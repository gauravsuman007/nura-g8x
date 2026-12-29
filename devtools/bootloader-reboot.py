# Restart into fastboot with the raw reboot syscall (run as root).
# The syscall shuts the GPU and UFS down while programs still run: the desktop then
# hits a dead GPU (external abort, can hang) and pending writes fail. So stop the
# desktop and remount everything read-only first.
import ctypes, os, subprocess, time
libc = ctypes.CDLL(None, use_errno=True)
for u in ("display-manager.service", "user@10000.service"):
    try: subprocess.run(["systemctl", "stop", u], timeout=8)
    except Exception as e: print(u, e)
os.sync()
with open("/proc/sysrq-trigger", "w") as f: f.write("u")   # emergency read-only remount (asynchronous)
for _ in range(20):
    time.sleep(0.25)
    if " / " in "".join(l for l in open("/proc/mounts") if l.split()[1] == "/" and "ro" in l.split()[3].split(",")): break
# LINUX_REBOOT_MAGIC1, MAGIC2, CMD_RESTART2 0xA1B2C3D4
libc.syscall(142, 0xfee1dead, 672274793, 0xA1B2C3D4, ctypes.c_char_p(b"bootloader"))
