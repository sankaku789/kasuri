export function connectionTargets(platform, argv, executable = 'kasuri') {
  const targets = platform === 'win32' ? [] : [{ name: 'local', command: executable, args: ['proxy'] }];
  for (let i = 0; i < argv.length; i += 2) {
    const flag = argv[i], host = argv[i + 1];
    if (!host || host.startsWith('-') || !['--ssh', '--wsl'].includes(flag)) {
      throw new Error('Usage: npm start -- [--ssh host] [--wsl distro]');
    }
    targets.push(flag === '--ssh'
      ? { name: host, command: 'ssh', args: ['-T', '--', host, 'kasuri', 'proxy'] }
      : { name: host, command: 'wsl.exe', args: ['-d', host, '--', 'kasuri', 'proxy'] });
  }
  if (!targets.length) throw new Error('On Windows, use npm start -- --wsl DISTRO or --ssh HOST');
  return targets;
}
