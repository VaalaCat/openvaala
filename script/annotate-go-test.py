import json
import sys
from collections import defaultdict


def escape(value):
    return value.replace('%', '%25').replace('\r', '%0D').replace('\n', '%0A')


def log(text):
    for line in text.splitlines(keepends=True):
        if line.lstrip().startswith(('::', '##[')):
            line = '| ' + line
        print(line, end='', flush=True)


output = defaultdict(list)
failures = []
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
    elif event['Action'] in ('pass', 'skip'):
        output.pop(key, None)

# 汇报最内层失败；没有测试名时保留编译或包级失败。
annotations = []
for package, test in dict.fromkeys(failures):
    prefix = test + '/' if test else ''
    if any(p == package and name != test and name.startswith(prefix) for p, name in failures):
        continue
    title = f'{package} {test}'.rstrip()
    message = ''.join(output[package, test]).strip() or 'No test diagnostic; see the step log.'
    annotations.append((title, message))
if len(annotations) > 10:
    annotations[9:] = [('Remaining Go test failures', '\n\n'.join(
        f'{title}: {message}' for title, message in annotations[9:]
    ))]
for title, message in annotations:
    title = escape(title).replace(':', '%3A').replace(',', '%2C')
    print(f'::error title={title}::{escape(message)}')
