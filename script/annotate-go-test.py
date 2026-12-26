import json
import re
import sys
from collections import defaultdict


def escape(value):
    return value.replace('%', '%25').replace('\r', '%0D').replace('\n', '%0A')


def log(text):
    for line in text.splitlines(keepends=True):
        if line.lstrip().startswith(('::', '##[')):
            line = '| ' + line
        print(line, end='', flush=True)


def split_diagnostics(lines, build_failed):
    diagnostics, logs = [], []
    continuation_indent = None
    for text in lines:
        for line in text.splitlines(keepends=True):
            stripped = line.lstrip()
            indent = len(line) - len(stripped)
            if build_failed or re.match(r'(?:.*_test\.go:\d+:|panic:|fatal error:)', stripped):
                continuation_indent = indent
                diagnostics.append(line)
            elif continuation_indent is not None and indent > continuation_indent:
                diagnostics.append(line)
            else:
                continuation_indent = None
                logs.append(line)
    return ''.join(diagnostics).strip(), ''.join(logs).strip()


output = defaultdict(list)
failures = []
build_failures = set()
for line in sys.stdin:
    try:
        event = json.loads(line)
    except ValueError:
        log(line)
        continue
    if not isinstance(event, dict) or 'Action' not in event:
        log(line)
        continue
    key = (event.get('Package', event.get('ImportPath', 'go test')), event.get('Test', ''))
    text = event.get('Output', '')
    if text:
        log(text)
        if not text.lstrip().startswith(('=== ', '--- ', 'FAIL\t', 'PASS\n')):
            output[key].append(text)
    if event['Action'] in ('fail', 'build-fail'):
        failures.append(key)
        if event['Action'] == 'build-fail':
            build_failures.add(key)
    elif event['Action'] in ('pass', 'skip'):
        output.pop(key, None)

# 汇报最内层失败；没有测试名时保留编译或包级失败。
annotations = []
for package, test in dict.fromkeys(failures):
    prefix = test + '/' if test else ''
    if any(p == package and name != test and name.startswith(prefix) for p, name in failures):
        continue
    title = f'{package} {test}'.rstrip()
    diagnostic, logs = split_diagnostics(output[package, test], (package, test) in build_failures)
    annotations.append((title, diagnostic or 'No test diagnostic; see the step log.', logs))
if len(annotations) > 10:
    annotations[9:] = [('Remaining Go test failures', '\n\n'.join(
        f'{title}: {diagnostic}' for title, diagnostic, _ in annotations[9:]
    ), '\n\n'.join(f'{title}: {logs}' for title, _, logs in annotations[9:] if logs))]
for title, diagnostic, logs in annotations:
    title = escape(title).replace(':', '%3A').replace(',', '%2C')
    header = f'::error title={title}::'
    message = escape('\n\n'.join(filter(None, (diagnostic, logs)))).encode('utf-8')
    limit = 4096 - len(header.encode('utf-8'))
    if len(message) > limit:
        suffix = b'... (see the step log)'
        message = re.sub(rb'%(?:[0-9A-F])?$', b'', message[:limit - len(suffix)]) + suffix
    print(header + message.decode('utf-8', errors='ignore'))
