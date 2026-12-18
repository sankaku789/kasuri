const SLASH = /^\/\/([A-Za-z][A-Za-z0-9_-]*)(?:[ \t\r\n]+([\s\S]*))?$/;
const SKILL = /^\$([a-z][a-z0-9_-]*(?::[a-z0-9][a-z0-9_-]*)?)(?:[ \t\r\n]+([\s\S]*))?$/;

export function parseInputCommand(value) {
  const slash = SLASH.exec(value);
  if (slash) {
    const name = slash[1];
    const args = (slash[2] ?? '').trim();
    if (name === 'review') {
      if (args) throw new Error('Usage: //review (reviews uncommitted changes inline on Codex)');
      return { kind: 'review', command: 'review', input: value, args: '' };
    }
    if (name === 'compact') return { kind: 'compact', command: 'compact', input: value, args };
    throw new Error(`Unknown command: //${name}. Supported commands: //review (Codex), //compact (Pi).`);
  }
  const skill = SKILL.exec(value);
  if (skill) {
    return {
      kind: 'skill',
      command: 'skill',
      input: value,
      name: skill[1],
      args: (skill[2] ?? '').trim(),
    };
  }
  return undefined;
}

export function checkCommandHarness(command, harness) {
  if (command.kind === 'review' && harness !== 'codex') throw new Error('//review requires a Codex thread.');
  if (command.kind === 'compact' && harness !== 'pi') throw new Error('//compact requires a Pi thread.');
  if (command.kind === 'skill' && harness !== 'pi' && harness !== 'codex') {
    throw new Error(`$${command.name} requires a Pi or Codex thread.`);
  }
}
