#!/usr/bin/python3
# Storage-stall watcher: runs from RAM (mlocked), reads only /proc and /sys, and writes thread states
# and kernel stacks to /dev/kmsg (kept in ramoops) when UFS stops completing requests.
import ctypes, glob, os, time

ctypes.CDLL(None).mlockall(3)
try:
    os.sched_setscheduler(0, os.SCHED_FIFO, os.sched_param(90))
except OSError:  # musl: not implemented; run under 'chrt -f 90' instead
    pass
kmsg = os.open('/dev/kmsg', os.O_WRONLY)

def log(s):
    os.write(kmsg, ('<4>stallw: ' + s[:900]).encode())

def read(p):
    try:
        with open(p) as f:
            return f.read()
    except OSError as e:
        return '?%s' % e.errno

disks = glob.glob('/sys/block/sd*/stat')

def io():
    done = busy = 0
    for p in disks:
        f = read(p).split()
        if len(f) > 8:
            done += int(f[0]) + int(f[4])
            busy += int(f[8])
    return done, busy

def stack(tid):
    return ' < '.join(l.split('] ')[-1].split('+')[0] for l in read('/proc/%s/stack' % tid).split('\n')[:7] if l)

def dump(n):
    log('dump %d io=%s' % (n, io()))
    for l in read('/proc/interrupts').split('\n'):
        if 'ufshcd' in l:
            log('irq ' + ' '.join(l.split()))
    for p in glob.glob('/proc/[0-9]*/task/[0-9]*/stat'):
        s = read(p)
        if ')' not in s:
            continue
        tid = s.split()[0]
        comm = s[s.index('(') + 1:s.rindex(')')]
        f = s[s.rindex(')') + 2:].split()
        st, cpu, rtprio, ticks = f[0], f[36], f[37], int(f[11]) + int(f[12])
        ufs = 'ufs' in comm
        if ufs or st == 'R' or (rtprio != '0' and st == 'D'):
            log('t %s %s %s cpu=%s rt=%s ticks=%d: %s' % (tid, comm, st, cpu, rtprio, ticks, stack(tid)))

last, since, n = io()[0], time.monotonic(), 0
log('armed')
while True:
    time.sleep(0.5)
    done, busy = io()
    now = time.monotonic()
    if done != last or not busy:
        last, since = done, now
    elif now - since > 4 and n < 3:
        n += 1
        dump(n)
        since = now
