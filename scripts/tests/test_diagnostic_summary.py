import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


class DiagnosticSummaryTest(unittest.TestCase):
    def test_private_values_never_pass_through(self):
        marker = 'secretDoNotShare'
        event = dict(Schema=1, Role='service', Event='transfer.send', Status='failed',
                     Cause=['timeout', marker], Stage='receipt', Reason=marker,
                     Bytes=123456789, UTC='2026-01-01T12:34:56Z', Pin=marker, Trace=123456789)
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, marker)
            path.write_text('\n'.join((json.dumps(event), json.dumps({**event, 'Event': marker}),
                                       json.dumps({**event, 'Cause': [marker], 'Stage': [marker]}),
                                       json.dumps({'pin': marker, 'lan_peer': '192.168.0.7'}),
                                       marker * 4096, json.dumps(event))))
            result = subprocess.run([sys.executable, Path(__file__).resolve().parents[1] / 'diagnostic-summary.py', path],
                                    capture_output=True, text=True, check=True)
            self.assertIn('2 service transfer.send failed receipt timeout', result.stdout)
            for private in (marker, '192.168', '123456789', '2026-01', '12:34'):
                self.assertNotIn(private, result.stdout + result.stderr)

    def test_structured_reasons_survive_across_clients(self):
        rows = [dict(Schema=1, Role='service', Event='peer.environment', Status='ok', PeerRef=1387, PeerOS='macos'),
                dict(Schema=1, Role='android', Event='transfer.send', Status='failed', Stage='wait_receiver',
                     Reason='peer_offline', PeerRef=1387),
                dict(Schema=1, Role='android', Event='transfer.download', Status='failed', Stage='publish',
                     Cause=['saf_publish_uncertain', 'IOException']),
                dict(Schema=1, Role='service', Event='transfer.receipt', Status='warning', Stage='receipt_query',
                     Reason='query_connect', Cause=['type_transferFailure', 'refused']),
                dict(Schema=1, Role='android', Event='pair.join', Status='failed',
                     Cause=['SSLHandshakeException', 'CertificateNotYetValidException']),
                dict(Schema=1, Role='desktop', Event='lan.bluetooth', Status='warning', Stage='gatt_status',
                     Reason='resource_in_use', Cause=['type_gattError']),
                dict(Schema=1, Role='desktop', Event='lan.bluetooth', Status='warning', Stage='gatt_le_connect',
                     Reason='timeout'),
                dict(Schema=1, Role='android', Event='lan.discovery', Status='warning', Stage='network',
                     Reason='ipv6_no_default_route'),
                dict(Schema=1, Role='android', Event='lan.attempt', Status='failed', Stage='tcp',
                     Cause=['ConnectException', 'errno_101']),
                dict(Schema=1, Role='desktop', Event='app.stop', Status='failed', ExitCode=1387)]
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, 'fixture.jsonl')
            path.write_text('\n'.join(map(json.dumps, rows)))
            result = subprocess.run([sys.executable, Path(__file__).resolve().parents[1] / 'diagnostic-summary.py', path],
                                    capture_output=True, text=True, check=True)
            for reason in ['peer_offline', 'saf_publish_uncertain', 'refused', 'app.stop failed',
                           'pair.join failed - CertificateNotYetValidException', 'lan.bluetooth warning gatt_status resource_in_use',
                           'lan.bluetooth warning gatt_le_connect timeout',
                           'lan.discovery warning network ipv6_no_default_route', 'lan.attempt failed tcp errno_101']:
                self.assertIn(reason, result.stdout)
            self.assertNotIn('1387', result.stdout)
            self.assertNotIn('macos', result.stdout)


if __name__ == '__main__':
    unittest.main()
