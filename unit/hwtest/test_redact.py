import os, types
m = types.ModuleType('h')
exec(open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'nura-hwtest')).read(), m.__dict__)
cases = ['aa:bb:cc:11:22:33', 'me@example.org', 'urn:gsma:imei:35000000-000000-0', '35000000-000000-0',
         '+49 151 0000000', '350000000000000', '89490000000000000000', '192.168.2.14',
         'fe80::1ff:fe23:4567:890a', '2001:db8:1:2:3:4:5:6', '52.520008, 13.404954', 'SSID: MyHomeNet']
for c in cases:
    out = m.redact('x ' + c + ' y')
    assert c.split()[-1] not in out, (c, out)
assert m.redact('on HomeNet5 ok', ['HomeNet5']) == 'on <network> ok'
for keep in ['kernel 7.0.0-sm8150', '94% Discharging 4.04 V', 'glmark2 534', 'at 13:27:29 ok', 'Mesa 26.3.1']:
    assert m.redact(keep) == keep, (keep, m.redact(keep))
print('redaction ok')
