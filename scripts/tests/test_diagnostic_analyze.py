import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / 'diagnostic-analyze.py'


def event(time, **changes):
    row = dict(Schema=1, UTC='2026-01-01T' + time + 'Z', Level='WARN', Role='android',
               Session=12, Seq=1, PeerRef=2, Task=5, Event='lan.inbound', Status='warning',
               Stage='tls', Cause=['SocketException', 'errno_1'])
    return json.dumps({**row, **changes})


class DiagnosticAnalyzeTest(unittest.TestCase):
    def analyze(self, lines, *args, success=True):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, 'example.jsonl')
            path.write_bytes(('\n'.join(lines)).encode())
            result = subprocess.run([sys.executable, SCRIPT, path, *args], capture_output=True, text=True)
            self.assertEqual(result.returncode == 0, success, result.stderr)
            return result.stdout if success else result.stderr

    def test_window_precedes_filters_and_uses_latest_time(self):
        rows = [event('12:10:00', Event='diagnostics.health', Level='INFO', Status='ok'),
                event('12:00:00'), event('12:00:01'), event('12:05:00', Task=8)]
        output = self.analyze(rows, '--event', 'lan.inbound')
        self.assertIn('Matched=2', output)
        self.assertIn('2 android 12 2 WARN lan.inbound warning tls - SocketException,errno_1', output)
        self.assertNotIn('diagnostics.health', output)

    def test_offset_end_and_session_scoped_timeline(self):
        rows = [event('12:02:00', Seq=3), event('12:01:30', Seq=2, ElapsedMS=43),
                event('12:01:30', Seq=1, Level='INFO', Status='begin'),
                event('12:01:00'), event('12:02:01')]
        for field, value in [('Session', 13), ('PeerRef', 3), ('Task', 6), ('Role', 'service')]:
            rows.append(event('12:01:31', **{field: value}))
        output = self.analyze(rows, '--minutes', '1', '--end', '2026-01-01T20:02:00+08:00',
                              '--role', 'android', '--session', '12', '--peer-ref', '2',
                              '--task', '5', '--timeline')
        self.assertIn('Matched=3', output)
        self.assertLess(output.index('begin'), output.index(' 43 '))
        self.assertLess(output.index(' 43 '), output.rindex('12:02:00Z'))

    def test_reused_peer_numbers_stay_separate(self):
        rows = [event('12:01:00'), event('12:02:00', Session=13), event('12:03:00', PeerRef=3)]
        output = self.analyze(rows, '--peer-ref', '2')
        self.assertIn('Matched=2', output)
        self.assertIn('1 android 12 2 WARN', output)
        self.assertIn('1 android 13 2 WARN', output)

    def test_malformed_input_does_not_leak_or_shift_window(self):
        rows = ['{', 'x' * 5000, 'null', event('12:00:00', UTC='bad'), event('13:00:00', Schema=9),
                event('13:00:00', Event=['private']),
                event('12:00:00', Role='service', Schema=2, Event='stream.request', Reason='read_failed',
                      Frames=['private'], Cause=[{}], Stage='private\ntext', Extra='private')]
        output = self.analyze(rows)
        self.assertIn('Matched=1', output)
        self.assertIn('Skipped=6', output)
        self.assertIn('service 12 2 WARN stream.request warning - read_failed', output)
        self.assertNotIn('private', output)

    def test_peer_platform_is_limited_to_known_service_events(self):
        rows = [event('12:01:00', Role='service', Event='peer.environment', PeerOS='macos'),
                event('12:02:00', Role='service', Event='peer.environment', PeerOS='privateMarker'),
                event('12:03:00', Role='service', PeerOS='windows')]
        for args in [(), ('--timeline',)]:
            output = self.analyze(rows, *args)
            self.assertIn('PeerOS', output)
            self.assertIn('macos', output)
            self.assertNotIn('privateMarker', output)
            self.assertNotIn('windows', output)

    def test_no_matches_and_invalid_arguments(self):
        rows = [event('12:00:00')]
        self.assertIn('Matched=0', self.analyze(rows, '--task', '999'))
        for args in [('--minutes', '0'), ('--end', '2026-01-01T12:00:00')]:
            self.analyze(rows, *args, success=False)
        self.analyze(['{}'], success=False)
