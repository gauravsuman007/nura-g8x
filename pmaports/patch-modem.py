#!/usr/bin/python3
# Add the G8x patch to Alpine's current gnome-control-center aport in pmaports' temp/, with
# pkgrel + 100 (+ patch level) so it wins over Alpine's build of the same version. Not pinned:
# a newer GNOME without the fix replaces it, like any GNOME update.
# usage: patch-modem.py <pmaports checkout> <alpine aports checkout> <nura pmaports dir>
# (libqmi, ModemManager and q6voiced are private builds inside nura-g8x-tweaks.)
import hashlib, os, re, shutil, sys

pmaports, aports, nura = sys.argv[1:4]
PATCHES = {
	# Settings > Mobile Network: enabling data with a newly picked APN saved autoconnect off
	"gnome-control-center": ["gnome-control-center-0100-wwan-commit-changes-to-new-apn.patch"],
}
# pkgrel = Alpine's + 100 + PATCHLEVEL: bump PATCHLEVEL whenever the patches change, so phones
# that have an older patched build of the same upstream version still upgrade
PATCHLEVEL = 2
for pkg, patches in PATCHES.items():
	src = os.path.join(aports, "community", pkg)
	dst = os.path.join(pmaports, "temp", pkg)
	if os.path.exists(dst):
		shutil.rmtree(dst)
	shutil.copytree(src, dst)
	a = open(os.path.join(dst, "APKBUILD")).read()
	rel = int(re.search(r"^pkgrel=(\d+)$", a, re.M).group(1)) + 100 + PATCHLEVEL
	a, n1 = re.subn(r"^pkgrel=\d+$", "pkgrel=%d" % rel, a, flags=re.M)
	assert n1 == 1, (pkg, n1)
	for patch in patches:
		shutil.copy(os.path.join(nura, "modem-patches", patch), dst)
		# append the patch as the last source entry, its checksum as the last sum
		a, n2 = re.subn(r'^(source="[^"]*?)\s*"', lambda m: m.group(1) + "\n\t" + patch + '\n\t"', a,
				count=1, flags=re.M | re.S)
		h = hashlib.sha512(open(os.path.join(dst, patch), "rb").read()).hexdigest()
		a, n3 = re.subn(r'^(sha512sums=".*?)\n"', lambda m: m.group(1) + "\n" + h + "  " + patch + '\n"', a,
				count=1, flags=re.M | re.S)
		assert (n2, n3) == (1, 1), (pkg, patch, n2, n3)
	open(os.path.join(dst, "APKBUILD"), "w").write(a)
	ver = re.search(r"^pkgver=(\S+)$", a, re.M).group(1)
	print("%s %s-r%d with %s" % (pkg, ver, rel, " ".join(patches)))
