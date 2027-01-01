#!/usr/bin/env python3
"""Summarize exported diagnostics locally. Never copy unknown fields or values."""

import json
import sys
from collections import Counter

ROLES = {'desktop', 'cli', 'service', 'android'}
EVENTS = set('''app.failed app.stop app.crash app.previous_exit app.update config.preferences config.destination
config.identity config.devices diagnostics.health diagnostics.export ipc.service ipc.request os.helper
os.notification lan.listener network.listener lan.connect lan.disconnect lan.retry lan.discovery
lan.listen lan.attempt lan.probe lan.scan lan.nearby lan.bluetooth tailnet.connect tailnet.disconnect
tailnet.retry tailnet.probe pair.join pair.invite pair.reconnect pair.verify transfer.send
transfer.receive transfer.upload transfer.download transfer.submit transfer.receipt transfer.clipboard
transfer.timeout transfer.channel clipboard.channel folder.browse folder.write stream.session
stream.request oneshot.send oneshot.receive share.request share.session service.start service.network service.stop'''.split())
STATUSES = {'warning', 'failed', 'retry', 'partial', 'cancelled', 'denied', 'expired'}
STAGES = set('''startup serve bind bind_fallback persist_endpoint listen heartbeat tcp tls handshake
network health recheck vpn resume manual candidates race udp_notify select
gatt_service gatt_characteristic gatt_advertise gatt_status gatt_scan
gatt_le_connect gatt_legacy_connect gatt_adapter_connect gatt_resolve gatt_read
mdns_register mdns_unregister mdns_browse mdns_resolve dial authenticate confirm approval channel payload publish
payload_read payload_write source_read receipt receipt_read receipt_write receipt_query query
read write open wait_receiver probe_link http claim helper_start helper_exit'''.split())
CAUSES = set('''timeout refused reset closed eof truncated permission disk_full not_found unreachable
CertificateNotYetValidException radio_unavailable resource_in_use device_not_connected disabled_by_policy
ble_unsupported disabled_by_user consent_required transport_unsupported bluetooth_error ble_denied vpn_restricted
ipv6_no_default_route errno_101 errno_113
advertising_stopped advertising_aborted advertising_incomplete
invalid_json address_in_use insufficient_space receiver_busy declined source_changed receipt_missing
clipboard_busy clipboard_invalid clipboard_failed approval_protocol approval_disconnected
saf_publish_uncertain saf_open_failed network_changed protocol_mismatch route_changed mdns_failed
peer_offline pairing_expired service_unavailable service_failed receive_timeout send_timeout
receipt_failed receipt_lost receipt_rejected receipt_invalid low_memory anr native_crash
receipt_uncertain identity_changed approval_timeout read_failed write_failed auth_failed expired
INVALID_STREAM CHECKSUM_MISMATCH RECEIPT_UNCERTAIN NETWORK_INTERRUPTED TRANSFER_BUSY
ACCESS_DENIED INBOX_UNWRITABLE INSUFFICIENT_SPACE FILE_CHANGED SocketTimeoutException
SecurityException StorageFull SourceChanged ReceiptMissing ClipboardDenied'''.split())


def summary(stream):
    counts = Counter()
    while line := stream.readline(4097):
        if len(line) > 4096:
            while line and not line.endswith(b'\n'):
                line = stream.readline(4097)
            continue
        try:
            row = json.loads(line)
        except (ValueError, RecursionError):
            continue
        if not isinstance(row, dict) or row.get('Schema') not in (1, 2):
            continue
        role, event, status = (row.get(k) for k in ('Role', 'Event', 'Status'))
        if not all(isinstance(v, str) for v in (role, event, status)):
            continue
        if role not in ROLES or event not in EVENTS or status not in STATUSES:
            continue
        stage = row.get('Stage')
        causes = row.get('Cause')
        codes = [row.get('Reason')] + (causes[::-1] if isinstance(causes, list) else [])
        fallback = 'IOException' if 'IOException' in codes else '-'
        reason = next((c for c in codes if isinstance(c, str) and c in CAUSES), fallback)
        counts[role, event, status, stage if isinstance(stage, str) and stage in STAGES else '-', reason] += 1
    return counts


if __name__ == '__main__':
    if len(sys.argv) != 2:
        sys.exit('Usage: python3 scripts/diagnostic-summary.py FILE.jsonl')
    try:
        with open(sys.argv[1], 'rb') as source:
            rows = summary(source)
    except OSError:
        sys.exit('Cannot read diagnostics.')
    print('Count Role Event Status Stage Cause')
    for key, count in rows.most_common():
        print(count, *key)
