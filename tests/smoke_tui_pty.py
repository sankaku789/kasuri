"""Exercise the Linux TUI in a PTY without paid model requests.

Usage: python3 tests/smoke_tui_pty.py ./kasuri
"""
import fcntl
import os
from pathlib import Path
import pty
import re
import select
import struct
import subprocess
import sys
import tempfile
import termios
import time


MOCK_PI = '''#!/usr/bin/env python3
import json, os, sys

if '--list-models' in sys.argv:
    print('provider model context max-out thinking images')
    print('fixture coder 32K 8K yes no')
    raise SystemExit(0)

def out(**packet):
    print(json.dumps(packet), flush=True)

for line in sys.stdin:
    p=json.loads(line)
    match p['type']:
        case 'get_state':
            out(id=p['id'],type='response',success=True,data={'sessionFile':os.path.join(os.getcwd(),'native.jsonl')})
        case 'prompt' if p['message']=='approve fixture':
            open('native.jsonl','a').close()
            out(type='extension_ui_request',method='confirm',id='fixture',title='Approve fixture?',isSafetyCritical=True,resources=['fixture-target-resource'])
        case 'prompt':
            pass
        case 'extension_ui_response':
            if p.get('confirmed') is True:
                out(type='message_end',message={'role':'assistant','content':[{'type':'text','text':'fixture approved'}]})
            out(type='agent_end')
        case 'abort':
            out(id=p['id'],type='response',command='abort',success=True)
            out(type='agent_end',messages=[{'role':'assistant','stopReason':'aborted'}])
'''


def run(binary):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        state = root / 'state'
        state.mkdir(mode=0o700)
        harness = root / 'pi'
        harness.write_text(MOCK_PI)
        harness.chmod(0o700)
        env = {**os.environ, 'KASURI_HOME': str(state), 'KASURI_BIN': binary, 'PATH': tmp + os.pathsep + os.environ['PATH'], 'TERM': 'xterm-256color'}
        clipboard = root / 'xclip'
        clipboard.write_text('#!/bin/sh\ncat > "$KASURI_TEST_CLIPBOARD"\n')
        clipboard.chmod(0o700)
        env.update(DISPLAY=':fixture', WAYLAND_DISPLAY='', KASURI_TEST_CLIPBOARD=str(root / 'copied'))
        daemon = subprocess.Popen([binary, 'daemon'], env=env)
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack('HHHH', 30, 120, 0, 0))
        tui = subprocess.Popen(['node', 'main.mjs'], env=env, cwd=Path(__file__).resolve().parent.parent / 'tui', stdin=slave, stdout=slave, stderr=slave)
        os.close(slave)
        stream = bytearray()

        def wait(expected, start=0):
            deadline = time.monotonic() + 6
            while expected not in stream[start:] and time.monotonic() < deadline:
                if select.select([master], [], [], 0.1)[0]:
                    stream.extend(os.read(master, 65536))
            assert expected in stream[start:], (expected, bytes(stream[-3000:]))

        def key(data):
            stamp = len(stream)
            os.write(master, data)
            return stamp

        try:
            wait(b'local online')
            wait('◆ Kasuri'.encode())
            wait(b'choose a harness', key(b'\x1bOQ'))
            wait(b'Project directory', key(b'\r'))
            wait(b'Project name', key(tmp.encode() + b'\r'))
            wait(b'harness starts on send', key(b'\r'))
            wait(b'Thread settings', key(b'\x1b[15~'))
            wait(b'Permission mode', key(b'\x1b[B\x1b[B'))
            wait(b'no_tools', key(b'\r'))
            wait(b'Thread setting saved', key(b'\r'))
            wait(b'Thread settings', key(b'\x1b[15~'))
            wait(b'fixture/coder', key(b'\r'))
            wait(b'Thread setting saved', key(b'\r'))
            wait(b'Waiting for your response', key(b'approve fixture\r'))
            wait(b'Review full request', key(b'\x1bOS'))
            wait(b'Resource: fixture-target-resource', key(b'\x1b[B\r'))
            wait(b'Approve once', key(b'\x1bOS'))
            key(b'\x1b[B\r')
            wait(b'fixture approved')
            wait(b'Completed')
            # Find the row and column of the rendered assistant response in the PTY frame.
            before = bytes(stream).rsplit(b'fixture approved', 1)[0]
            positions = list(re.finditer(rb'\x1b\[(\d+);(\d+)H', before))
            position = positions[-1]
            row, col = map(int, position.groups())
            prefix = re.sub(rb'\x1b\[[0-?]*[ -/]*[@-~]', b'', before[position.end():]).decode()
            col += sum(2 if ch in '界' else 1 for ch in prefix)
            mouse = lambda button, x, end='M': f'\x1b[<{button};{x};{row}{end}'.encode()
            wait(b'Text selected', key(mouse(0, col) + mouse(32, col + 15) + mouse(0, col + 15, 'm')))
            assert not (root / 'copied').exists(), 'selection unexpectedly auto-copied'
            wait(b'Copied to clipboard', key(b'\x03'))
            assert 'fixture approved' in (root / 'copied').read_text()
            key(mouse(0, col) + mouse(0, col, 'm'))
            wait(b'Running', key(b'cancel fixture\r'))
            wait(b'Interrupted', key(b'\x1b'))
            key(b'\x03')
            assert tui.wait(timeout=5) == 0
            print('PASS: guided thread creation, approval, response, and cancellation through the TUI')
        finally:
            if tui.poll() is None:
                tui.terminate()
                tui.wait(timeout=6)
            os.close(master)
            daemon.terminate()
            daemon.wait(timeout=8)


if __name__ == '__main__':
    run(str(Path(sys.argv[1]).resolve()))
