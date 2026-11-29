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
