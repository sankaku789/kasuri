import assert from 'node:assert/strict';
import test from 'node:test';
import { checkCommandHarness, parseInputCommand } from './commands.mjs';

test('parses explicit commands without touching normal prompts or code', () => {
  assert.deepEqual(parseInputCommand('//review'), { kind: 'review', command: 'review', input: '//review', args: '' });
  assert.deepEqual(parseInputCommand('//compact focus on tests'), { kind: 'compact', command: 'compact', input: '//compact focus on tests', args: 'focus on tests' });
  assert.deepEqual(parseInputCommand('$review'), { kind: 'skill', command: 'skill', input: '$review', name: 'review', args: '' });
  assert.deepEqual(parseInputCommand('$review check tests\nsecond line'), { kind: 'skill', command: 'skill', input: '$review check tests\nsecond line', name: 'review', args: 'check tests\nsecond line' });
  for (const value of ['/review', '!git status', '$100', 'cost $100', 'echo $review', 'Use $review', '$HOME', '$review(x)', '// comment', 'const x = 1; // review', 'https://example.com/review']) {
    assert.equal(parseInputCommand(value), undefined, value);
  }
});

test('rejects unknown or malformed explicit commands instead of sending prompts', () => {
  assert.throws(() => parseInputCommand('//unknown'), /Unknown command: \/\/unknown/);
  assert.throws(() => parseInputCommand('//review extra'), /Usage: \/\/review/);
  assert.throws(() => checkCommandHarness(parseInputCommand('//review'), 'pi'), /requires a Codex thread/);
  assert.throws(() => checkCommandHarness(parseInputCommand('//compact'), 'codex'), /requires a Pi thread/);
  assert.throws(() => checkCommandHarness(parseInputCommand('$review'), 'opencode'), /requires a Pi or Codex thread/);
});
