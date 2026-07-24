'use strict';

// Thin Node shim: locate the bundled Go binary for this platform (or a
// PHANTOMPKG_BIN override) and exec it, passing through argv, stdio, and the
// exit code. The npm package is just a delivery vehicle for the compiled
// `phantompkg` binary — the gate itself is pure Go.
//
// phantompkg is pure Go (no cgo), so the package ships prebuilt binaries for
// darwin and linux on both arm64 and amd64.

const { spawnSync } = require('child_process');
const path = require('path');
const fs = require('fs');

function isExecutable(p) {
  try {
    fs.accessSync(p, fs.constants.X_OK);
    return fs.statSync(p).isFile();
  } catch {
    return false;
  }
}

function launch(name) {
  const override = process.env[`${name.toUpperCase()}_BIN`];
  const bundled = path.join(
    __dirname,
    '..',
    'dist',
    `${process.platform}-${process.arch}`,
    name
  );

  const bin = [override, bundled].filter(Boolean).find(isExecutable);

  if (!bin) {
    console.error(
      `${name}: no prebuilt binary for ${process.platform}-${process.arch}.`
    );
    console.error(
      'This package ships darwin/linux on arm64/amd64. On anything else, build'
    );
    console.error('from source (needs Go and the hookshot sibling repo):');
    console.error('  git clone https://github.com/adamsjack711-ux/phantompkg');
    console.error('  cd phantompkg && make build');
    console.error(`then point ${name.toUpperCase()}_BIN at the resulting binary.`);
    process.exit(1);
  }

  const result = spawnSync(bin, process.argv.slice(2), { stdio: 'inherit' });
  if (result.error) {
    console.error(`${name}: ${result.error.message}`);
    process.exit(1);
  }
  process.exit(result.status ?? 1);
}

module.exports = launch;
