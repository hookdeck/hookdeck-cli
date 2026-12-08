// Tests for bin/hookdeck.js (the npm shim). No dependencies: `npm test`
const { test } = require('node:test');
const assert = require('node:assert');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const archMap = { x64: 'amd64', arm64: 'arm64', ia32: '386' };

// Lay out the shim and its fixture as they would appear in the npm package.
function setup(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'hookdeck-shim-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.mkdirSync(path.join(dir, 'bin'));
  fs.copyFileSync(path.join(__dirname, '..', 'bin', 'hookdeck.js'), path.join(dir, 'bin', 'hookdeck.js'));
  const binDir = path.join(dir, 'binaries', `${process.platform}-${archMap[process.arch] || process.arch}`);
  fs.mkdirSync(binDir, { recursive: true });
  const bin = path.join(binDir, process.platform === 'win32' ? 'hookdeck.exe' : 'hookdeck');
  return { bin, shim: path.join(dir, 'bin', 'hookdeck.js') };
}

function run(shim, args) {
  const child = spawn(process.execPath, [shim, ...args], { stdio: ['ignore', 'pipe', 'pipe'] });
  let out = '';
  child.stdout.on('data', (d) => (out += d));
  return { child, done: new Promise((resolve) => child.on('close', (code, signal) => resolve({ code, signal, out }))) };
}

test('propagates exit code and arguments', async (t) => {
  const { bin, shim } = setup(t);
  // Use a native executable on each platform. Node runs the fixture passed through the shim.
  fs.copyFileSync(process.execPath, bin);
  const fixture = path.join(path.dirname(bin), 'fixture.js');
  fs.writeFileSync(fixture, 'console.log(JSON.stringify(process.argv.slice(2))); process.exitCode = 7;\n');
  const args = ['listen', 'with spaces', '', 'a"b'];
  const { code, out } = await run(shim, [fixture, ...args]).done;
  assert.strictEqual(code, 7);
  assert.deepStrictEqual(JSON.parse(out), args);
});

for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
  test(`forwards ${sig} to the CLI process`, { skip: process.platform === 'win32' }, async (t) => {
    // The fake binary records the signal it receives and exits 0 on it. It also gives up
    // after ~5s so it never outlives the test if the signal is not forwarded.
    const { bin, shim } = setup(t);
    fs.writeFileSync(bin,
      `#!/bin/sh\ntrap 'echo got-${sig} > "${'$'}(dirname "${'$'}0")/got"; exit 0' ${sig.slice(3)}\n` +
        `echo ready > "${'$'}(dirname "${'$'}0")/ready"\ni=0; while [ $i -lt 50 ]; do sleep 0.1; i=$((i+1)); done\n`,
      { mode: 0o755 }
    );
    const got = path.dirname(bin);
    const child = spawn(process.execPath, [shim], { stdio: 'ignore' });
    const exited = new Promise((resolve) => child.on('exit', resolve));
    for (let i = 0; i < 100 && !fs.existsSync(path.join(got, 'ready')); i++) {
      await new Promise((r) => setTimeout(r, 50));
    }
    child.kill(sig);
    await Promise.race([exited, new Promise((r) => setTimeout(r, 3000))]);
    await new Promise((r) => setTimeout(r, 300));
    const received = fs.existsSync(path.join(got, 'got')) ? fs.readFileSync(path.join(got, 'got'), 'utf8').trim() : '';
    // let a non-forwarded fake binary time out on its own before removing its directory
    child.kill('SIGKILL');
    assert.strictEqual(received, `got-${sig}`);
  });
}

// Ctrl-C on Windows is not a POSIX signal: the console sends CTRL_C_EVENT to every process
// attached to it (the shim and the CLI), and Node's child.kill('SIGINT') is a forced
// TerminateProcess. The shim must therefore not "forward" SIGINT there, or it would kill
// the CLI mid graceful shutdown.
test('Ctrl-C on Windows lets the CLI shut down gracefully', { skip: process.platform !== 'win32' }, async (t) => {
  const { bin, shim } = setup(t);
  fs.copyFileSync(process.execPath, bin);
  const dir = path.dirname(bin);
  const fixture = path.join(dir, 'fixture.js');
  // Fake CLI: on SIGINT (Node's mapping of console Ctrl-C) take 500ms to "shut down", then
  // exit 0. It gives up after 20s so it never outlives the test.
  fs.writeFileSync(fixture,
    `const fs = require('fs'), path = require('path');\n` +
      `process.on('SIGINT', () => {\n` +
      `  fs.writeFileSync(path.join(__dirname, 'got'), 'x');\n` +
      `  setTimeout(() => { fs.writeFileSync(path.join(__dirname, 'clean'), 'x'); process.exit(0); }, 500);\n` +
      `});\n` +
      `fs.writeFileSync(path.join(__dirname, 'ready'), 'x');\n` +
      `setTimeout(() => process.exit(3), 20000);\n`);
  const helper = path.join(__dirname, 'send-ctrl-c.ps1');
  const child = spawn('powershell.exe',
    ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', helper,
      '-Node', process.execPath, '-Shim', shim, '-Fixture', fixture, '-ReadyFile', path.join(dir, 'ready')],
    { stdio: ['ignore', 'pipe', 'pipe'] });
  let out = '';
  child.stdout.on('data', (d) => (out += d));
  child.stderr.on('data', (d) => (out += d));
  const finished = new Promise((resolve) => child.on('close', resolve));
  const watchdog = setTimeout(() => child.kill(), 60000);
  await finished;
  clearTimeout(watchdog);
  // the helper kills the shim's process tree itself; this is a backstop
  const pid = /PID=(\d+)/.exec(out);
  if (pid) spawn('taskkill', ['/T', '/F', '/PID', pid[1]], { stdio: 'ignore' });
  await new Promise((r) => setTimeout(r, 300));
  const has = (f) => fs.existsSync(path.join(dir, f));
  // "got" proves the Ctrl-C was delivered at all; without it the other asserts mean nothing.
  assert.ok(has('got'), `Ctrl-C never reached the CLI:\n${out}`);
  assert.ok(has('clean'), `CLI was killed before finishing graceful shutdown:\n${out}`);
  assert.match(out, /EXIT=0\r?\n/, `shim exit code was not 0:\n${out}`);
});
