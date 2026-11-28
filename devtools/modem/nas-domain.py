#!/usr/bin/python3
# Show or set the modem's NAS service domain preference over QRTR (qmicli cannot set it).
# usage: nas-domain.py [cs-only|cs-ps]   (ModemManager now fixes cs-only itself; cs-only is for testing that)
# With "cs-only" the modem never attaches packet service, and LTE (packet only) is not used.
# libqmi data/qmi-service-nas.json: Set System Selection Preference 0x0033, TLV 0x17 change
# duration (u8, 1 = permanent), TLV 0x18 service domain (u32, 2 = CS+PS); Get is 0x0034.
import select, socket, struct, sys, time
NAMES = {0: "cs-only", 1: "ps-only", 2: "cs-ps", 3: "ps-attach", 4: "ps-detach"}

ns = socket.socket(socket.AF_QIPCRTR, socket.SOCK_DGRAM)
ns.sendto(struct.pack("<5I", 10, 3, 0, 0, 0), (1, 0xfffffffe))  # lookup service 3 (NAS)
addr = None
while addr is None:
	if not select.select([ns], [], [], 5)[0]:
		sys.exit("NAS service not found")
	cmd, svc, _, node, port = struct.unpack_from("<5I", ns.recv(64))
	if cmd == 4 and svc == 3:
		addr = (node, port)
s = socket.socket(socket.AF_QIPCRTR, socket.SOCK_DGRAM)

def request(txn, msg, tlvs=b""):
	s.sendto(struct.pack("<BHHH", 0, txn, msg, len(tlvs)) + tlvs, addr)
	end = time.time() + 10
	while time.time() < end and select.select([s], [], [], end - time.time())[0]:
		d = s.recv(65536)
		flags, t, mid, ln = struct.unpack_from("<BHHH", d)
		if flags != 2 or t != txn:
			continue
		out, p = {}, 7
		while p + 3 <= len(d):
			typ, n = struct.unpack_from("<BH", d, p)
			out[typ] = d[p + 3:p + 3 + n]
			p += 3 + n
		result, error = struct.unpack("<HH", out[2])
		if result:
			sys.exit("QMI error %d on message 0x%x" % (error, msg))
		return out
	sys.exit("no response to message 0x%x" % msg)

def domain(txn):
	v = request(txn, 0x34).get(0x18)
	return NAMES.get(struct.unpack("<I", v)[0], v.hex()) if v else "not reported"

print("service domain:", domain(1))
VALUES = {"cs-only": 0, "cs-ps": 2}
if sys.argv[1:2] and sys.argv[1] in VALUES:
	request(2, 0x33, struct.pack("<BHB", 0x17, 1, 1) + struct.pack("<BHI", 0x18, 4, VALUES[sys.argv[1]]))
	time.sleep(5)
	print("service domain now:", domain(3))
