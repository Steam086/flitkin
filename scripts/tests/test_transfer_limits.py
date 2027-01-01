from pathlib import Path
import re
import unittest


ROOT = Path(__file__).resolve().parents[2]
DESKTOP = ROOT / "desktop/internal"
ANDROID = ROOT / "android/src/main/kotlin/com/flitkin/bridge"


def number(path, name):
    literal, = re.findall(rf"\b{name}\s*=\s*([0-9_]+)L?(?:\s*(?:shl|<<)\s*(\d+))?\s*$",
                          path.read_text(), re.MULTILINE)
    return int(literal[0]) << int(literal[1] or 0)


class TransferLimits(unittest.TestCase):
    def test_manifest_limits(self):
        for file, go, kotlin, expected in (
            ("api/api.go", "MaxBatchFiles", "MAX_BATCH_FILES", 10_000),
            ("files/names.go", "MaxNameBytes", "MAX_FILE_NAME_BYTES", 220),
            ("files/names.go", "MaxFileBytes", "MAX_FILE_BYTES", 64 << 30),
        ):
            with self.subTest(limit=go):
                self.assertEqual(number(DESKTOP / file, go), expected)
                self.assertEqual(number(ANDROID / "Manifest.kt", kotlin), expected)

    def test_transfer_deadlines(self):
        for file, go, kotlin_file, kotlin, unit in (
            ("oneshot", "oneShotConfirmWait", "OneShotProtocol", "SHOT_CONFIRM_SECONDS", 1),
            ("oneshot", "oneShotOfferWait", "OneShotProtocol", "SHOT_OFFER_SECONDS", 1),
            ("send", "fileOfferWait", "SendAttempt", "FILE_OFFER_MS", 1_000),
            ("send", "approvalGrace", "SendAttempt", "APPROVAL_GRACE_MS", 1_000),
            ("send", "transferStall", "SendAttempt", "TRANSFER_STALL_MILLIS", 1_000),
            ("receipts", "receiptQueryWait", "SendAttempt", "RECEIPT_QUERY_MS", 1_000),
        ):
            with self.subTest(stage=go):
                code = (DESKTOP / "core" / f"{file}.go").read_text()
                duration, = re.findall(rf"\b{go}\s*=\s*(?:(\d+)\s*\*\s*)?time\.(Second|Minute)\b", code)
                seconds = int(duration[0] or 1) * (60 if duration[1] == "Minute" else 1)
                self.assertEqual(number(ANDROID / f"{kotlin_file}.kt", kotlin), seconds * unit)
