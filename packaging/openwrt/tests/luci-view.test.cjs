// Run with node --test packaging/openwrt/tests/luci-view.test.cjs
const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { runInNewContext } = require('node:vm');

// Evaluate the LuCI module in a test scope, without exporting internals to LuCI.
const source = readFileSync(join(__dirname, '../files/luci-view-ltmesh.js'), 'utf8');
const { redact, run, text } = runInNewContext(`(function() {
	const view = { extend: () => ({ redact, run, text }) };
	${source}
})()`, {
	_: value => value,
	document: { createTextNode: value => ({ textContent: value }) },
	fs: { exec: async (_, args) => {
		if (args[0] === 'rpc') throw new Error('private RPC details');
		return { code: 1, stderr: 'private helper details' };
	} }
});

test('log display and copy remove credentials, invite links and full keys', () => {
	for (const input of ['ltmesh://join?profile=hidden', 'Bearer hidden', 'invite=hidden',
		'"token":"hidden"', 'private_key: hidden', 'peerKey=' + 'a'.repeat(64)]) {
		assert.doesNotMatch(redact(input), /hidden|[a-f0-9]{64}/i);
	}
	assert.equal(redact('peer online · relay'), 'peer online · relay');
});

test('status fields use text nodes and preserve numeric zero', () => {
	assert.equal(text(0).textContent, '0');
	assert.equal(text('<b>peer</b>').textContent, '<b>peer</b>');
	assert.equal(text(null).textContent, '—');
});

test('RPC and helper errors have distinct safe messages', async () => {
	await assert.rejects(run(['rpc']), /^Error: LuCI RPC unavailable\. Check your session and permissions\.$/);
	await assert.rejects(run(['status']), /^Error: Local helper failed\. Check the node service and its configuration\.$/);
});
