import assert from 'node:assert/strict';
import test from 'node:test';
import { EventEmitter } from 'node:events';
import { Writable } from 'node:stream';
import { clipboardCommand, copySelection } from './clipboard.mjs';

test('WSL sends Japanese text and newlines to Windows through stdin, not command arguments', async () => {
  const text = '日本語\n"quoted"';
  const result = await copySelection(text, { platform: 'linux', kernel: '6.6-microsoft-standard-WSL2', env: {}, launch(command, args) {
    assert.equal(command, 'powershell.exe');
    assert.ok(args.every((arg) => !arg.includes(text)));
    const child = new EventEmitter();
    child.stdin = new Writable({ write(chunk, _encoding, cb) {
      assert.equal(Buffer.from(chunk.toString(), 'base64').toString('utf8'), text);
      cb();
    }, final(cb) { cb(); queueMicrotask(() => child.emit('exit', 0)); } });
    return child;
  } });
  assert.equal(result, true);
});

test('a failed native copy cannot report success', async () => {
  assert.equal(clipboardCommand('linux', {}, 'generic'), undefined);
  assert.match(await copySelection('text', { platform: 'linux', kernel: 'generic', env: {} }), /unavailable/);
  const result = await copySelection('text', { platform: 'darwin', launch() {
    const child = new EventEmitter();
    child.stdin = new Writable({ write(_chunk, _encoding, cb) { cb(); } });
    queueMicrotask(() => child.emit('exit', 1));
    return child;
  } });
  assert.match(result, /failed/);
});
