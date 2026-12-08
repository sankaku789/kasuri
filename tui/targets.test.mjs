import assert from 'node:assert/strict';
import test from 'node:test';
import { connectionTargets } from './targets.mjs';

test('Windows uses WSL and SSH without trying a native daemon', () => {
  assert.deepEqual(connectionTargets('win32', ['--wsl', 'Ubuntu Dev', '--ssh', 'box']), [
    { name: 'Ubuntu Dev', command: 'wsl.exe', args: ['-d', 'Ubuntu Dev', '--', 'kasuri', 'proxy'] },
    { name: 'box', command: 'ssh', args: ['-T', '--', 'box', 'kasuri', 'proxy'] },
  ]);
  assert.throws(() => connectionTargets('win32', []), /--wsl DISTRO/);
});

test('POSIX retains local socket proxy and rejects invalid host flags', () => {
  assert.deepEqual(connectionTargets('linux', [], '/tmp/kasuri'), [{ name: 'local', command: '/tmp/kasuri', args: ['proxy'] }]);
  assert.throws(() => connectionTargets('linux', ['--ssh', '-T']), /Usage/);
  assert.throws(() => connectionTargets('linux', ['--wsl']), /Usage/);
});
