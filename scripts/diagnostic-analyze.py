#!/usr/bin/env python3
"""Inspect a private FlitKin export locally. Use diagnostic-summary.py for public reports."""

import argparse
from collections import Counter
from datetime import datetime, timedelta, timezone
import json
import re
import sys


ROLES = ('android', 'desktop', 'service', 'cli')
CODE = re.compile(r'[a-zA-Z0-9_.-]{1,96}')
GROUP = 'Role Session PeerRef Level Event Status Stage Reason Cause PeerOS'.split()
DETAIL = 'Role Session Seq PeerRef Task ElapsedMS Level Event Status Stage Reason Cause PeerOS'.split()


def timestamp(value):
    if not isinstance(value, str):
        raise ValueError
    try:
        instant = datetime.fromisoformat(value[:-1] + '+00:00' if value.endswith('Z') else value)
        if instant.tzinfo is None:
            raise ValueError
        return instant.astimezone(timezone.utc)
    except OverflowError as error:
        raise ValueError from error


def utc(instant):
    return instant.isoformat().replace('+00:00', 'Z')


def code(value):
    return value if isinstance(value, str) and CODE.fullmatch(value) else '-'


def parse(line):
    raw = json.loads(line)
    if not isinstance(raw, dict) or type(raw.get('Schema')) is not int or raw['Schema'] not in (1, 2):
        raise ValueError
    row = {key: code(raw.get(key)) for key in ('Role', 'Level', 'Event', 'Status', 'Stage', 'Reason')}
    if row['Role'] not in ROLES or '-' in (row['Event'], row['Status']):
        raise ValueError
    row['UTC'] = timestamp(raw.get('UTC'))
    for key in ('Session', 'Seq', 'PeerRef', 'Task', 'ElapsedMS'):
        number = raw.get(key)
        if type(number) is int and 0 <= number < 2**64:
            row[key] = number
    platform = raw.get('PeerOS')
    if (row['Role'] == 'service' and row['Event'] == 'peer.environment' and row.get('PeerRef')
            and platform in ('android', 'macos', 'windows', 'linux', 'unknown')):
        row['PeerOS'] = platform
    causes = raw.get('Cause')
    row['Cause'] = ','.join(code(c) for c in causes[:9]) if isinstance(causes, list) and causes else '-'
    return row


def read_export(source):
    rows = []
    skipped = 0
    while line := source.readline(4097):
        if len(line) > 4096:
            while line and not line.endswith(b'\n'):
                line = source.readline(4097)
            skipped += 1
            continue
        try:
            rows.append(parse(line))
        except (ValueError, RecursionError):
            skipped += 1
    return rows, skipped


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('file', help='exported JSONL file')
    parser.add_argument('--minutes', type=int, default=10, help='window length in minutes (default 10)')
    parser.add_argument('--end', type=timestamp, help='ISO 8601 with Z or UTC offset (default latest record)')
    parser.add_argument('--role', choices=ROLES)
    parser.add_argument('--event', help='exact event name, e.g. stream.session')
    parser.add_argument('--session', type=int)
    parser.add_argument('--peer-ref', type=int, help='temporary peer number within a session')
    parser.add_argument('--task', type=int, help='task number within a session')
    parser.add_argument('--timeline', action='store_true', help='show individual events in time order')
    args = parser.parse_args()
    if args.minutes <= 0:
        parser.error('--minutes must be positive')
    try:
        with open(args.file, 'rb') as source:
            rows, skipped = read_export(source)
    except OSError:
        sys.exit('Cannot read diagnostics.')
    if not rows:
        sys.exit('No valid diagnostic records.')
    end = args.end or max(row['UTC'] for row in rows)
    try:
        start = end - timedelta(minutes=args.minutes)
    except OverflowError:
        parser.error('time window out of range')
    filters = {'Role': args.role, 'Session': args.session, 'PeerRef': args.peer_ref,
               'Task': args.task, 'Event': args.event}
    matches = [row for row in rows if start < row['UTC'] <= end and
               all(value is None or row.get(key) == value for key, value in filters.items())]
    print(f'Private ({utc(start)}, {utc(end)}] Matched={len(matches)} Skipped={skipped}')
    if args.timeline:
        print('UTC', *DETAIL)
        matches.sort(key=lambda r: (r['UTC'], r['Role'], r.get('Session', 0), r.get('Seq', 0)))
        for row in matches:
            print(utc(row['UTC']), *(row.get(key, '-') for key in DETAIL))
    else:
        print('Count', *GROUP)
        counts = Counter(tuple(row.get(key, '-') for key in GROUP) for row in matches)
        for group, count in counts.most_common():
            print(count, *group)


if __name__ == '__main__':
    main()
