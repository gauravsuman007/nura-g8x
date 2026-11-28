#!/usr/bin/python3
# Add the q6voice nodes (VoiceMMode1, the SM8150 ADSP call path; sdm845-mainline voice series) (pmaports/audio-fragment.dtsi, "Voice calls") to the shipped G8x DTB without
# rebuilding it from another tree: decompile, insert, recompile. Everything else stays as shipped.
# usage: dtb-add-voice.py IN.dtb OUT.dtb
import re, subprocess, sys, tempfile, os
src, dst = sys.argv[1:3]
d = tempfile.mkdtemp()
subprocess.run(['dtc', '-I', 'dtb', '-O', 'dts', '-q', src, '-o', d + '/a.dts'], check=True)
s = open(d + '/a.dts').read()
assert 'qcom,q6mvm' not in s, 'already has the voice nodes'
ph = max(int(x, 16) for x in re.findall(r'phandle = <(0x[0-9a-f]+)>', s) if int(x, 16) < 0x7ffffff0) + 1
APR = '/soc@0/remoteproc@17300000/glink-edge/apr'
nodes = '''					q6mvm: apr-service@9 {
						compatible = "qcom,q6mvm";
						reg = <0x09>;

						q6voicedai: dais {
							compatible = "qcom,q6voice-dais";
							#address-cells = <0x01>;
							#size-cells = <0x00>;
							#sound-dai-cells = <0x01>;
							phandle = <%#x>;

							dai@1 {
								reg = <0x01>;
							};
						};
					};

					q6cvs: apr-service@a {
						compatible = "qcom,q6cvs";
						reg = <0x0a>;
					};

					q6cvp: apr-service@b {
						compatible = "qcom,q6cvp";
						reg = <0x0b>;
					};

''' % ph
a = '\t\t\t\t\tq6asm: apr-service@7 {'
assert s.count(a) == 1; s = s.replace(a, nodes + a)
link = '''		voice-dai-link {
			link-name = "VoiceMMode1";

			cpu {
				sound-dai = <%#x 0x01>;
			};
		};

''' % ph
b = '\t\tspeaker-dai-link {'
assert s.count(b) == 1; s = s.replace(b, link + b)
sym = '\t__symbols__ {\n'
assert s.count(sym) == 1
s = s.replace(sym, sym + ''.join('\t\t%s = "%s";\n' % (l, p) for l, p in (
	('q6mvm', APR + '/apr-service@9'), ('q6voicedai', APR + '/apr-service@9/dais'),
	('q6cvs', APR + '/apr-service@a'), ('q6cvp', APR + '/apr-service@b'))))
open(d + '/b.dts', 'w').write(s)
subprocess.run(['dtc', '-I', 'dts', '-O', 'dtb', '-q', '-o', dst, d + '/b.dts'], check=True)
print('ok phandle %#x' % ph, os.path.getsize(dst))
