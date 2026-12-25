'use strict';

'require view';
'require fs';

var HELPER = '/usr/libexec/ltmesh-luci';
var JOIN_PATH = '/tmp/ltmesh-luci-join.json';

function helperError(result) {
	var text = (result && result.stderr) || (result && result.stdout) || '';
	text = String(text).trim();
	return text || 'ltmesh helper failed';
}

return view.extend({
	render: function() {
		var self = this;
		var statusBox = E('pre', { 'class': 'cbi-value-field', style: 'white-space:pre-wrap' }, _('Loading...'));
		var logsBox = E('pre', { 'class': 'cbi-value-field', style: 'white-space:pre-wrap;max-height:26em;overflow:auto' }, '');
		var message = E('p', { 'class': 'cbi-value-description' }, '');
		var inviteInput = E('input', {
			type: 'text', style: 'width:100%', spellcheck: 'false',
			placeholder: 'ltmesh://join?profile=...'
		});
		var busy = false;

		function setMessage(text, error) {
			message.style.color = error ? 'var(--error-color, #c00)' : '';
			message.textContent = text || '';
		}

		function run(args) {
			return fs.exec(HELPER, args).then(function(result) {
				if (!result || result.code !== 0)
					throw new Error(helperError(result));
				return result.stdout || '';
			});
		}

		function refreshStatus() {
			return run(['status']).then(function(text) {
				var data = JSON.parse(text);
				var node = data.node || {};
				var core = data.core || {};
				var control = data.control || {};
				var lease = control.lease || null;
				var peers = data.peers || [];
				var services = data.services || [];
				var routes = data.lan_routes || [];
				var lines = [
					'Node: ' + (node.name || '-') + '  Version: ' + (data.version || '-'),
					'Core: ' + (core.running ? 'running' : 'stopped') + '  Error: ' + (core.last_error || '-'),
					'Identity: ' + ((data.identity && data.identity.public_key) || '-'),
					'Control: ' + (control.connected ? 'connected' : 'disconnected')
						+ '  Network: ' + (control.network || '-')
						+ '  Lease: ' + (lease && lease.virtual_ip ? lease.virtual_ip : '-'),
					'Peers: ' + peers.length + '  Services: ' + services.length + '  LAN routes: ' + routes.length
				];
				peers.forEach(function(peer) {
					lines.push('  peer ' + (peer.name || '-') + ' ' + (peer.connected ? 'connected' : 'offline')
						+ ' path=' + (peer.path || '-') + ' ip=' + (peer.virtual_ip || '-'));
				});
				statusBox.textContent = lines.join('\n');
			});
		}

		function refreshLogs() {
			return run(['logs', '200']).then(function(text) {
				var data = JSON.parse(text);
				var entries = data.entries || [];
				logsBox.textContent = entries.map(function(entry) {
					return (entry.time || '') + ' ' + (entry.level || '') + ' ' + (entry.message || '');
				}).join('\n');
			});
		}

		function refresh() {
			return Promise.all([refreshStatus(), refreshLogs()]).catch(function(error) {
				setMessage('Refresh failed: ' + error.message, true);
			});
		}

		function coreAction(name) {
			if (busy) return;
			busy = true;
			run([name]).then(function() {
				setMessage('Core ' + name + ' succeeded.', false);
				return refresh();
			}).catch(function(error) {
				setMessage('Core ' + name + ' failed: ' + error.message, true);
			}).finally(function() { busy = false; });
		}

		function importInvite() {
			var link = inviteInput.value.trim();
			if (!link) {
				setMessage('Paste a ltmesh://join link first.', true);
				return;
			}
			if (busy) return;
			busy = true;
			setMessage('Importing invite...', false);
			fs.write(JOIN_PATH, JSON.stringify({ link: link }), 384).then(function() {
				return run(['import-file', JOIN_PATH]);
			}).then(function() {
				inviteInput.value = '';
				setMessage('Invite imported; core start requested.', false);
				return refresh();
			}).catch(function(error) {
				setMessage('Invite import failed: ' + error.message, true);
			}).finally(function() { busy = false; });
		}

		var root = E('div', { 'class': 'cbi-map' }, [
			E('h2', {}, _('ltmesh')),
			E('div', { 'class': 'cbi-map-descr' }, _('Local node status and control through the loopback management API. LuCI login protects this page; the node management token is never sent to the browser.')),
			E('div', { 'class': 'cbi-section' }, [
				E('h3', {}, _('Status')),
				statusBox,
				E('div', { 'class': 'cbi-value' }, [
					E('button', { 'class': 'cbi-button cbi-button-apply', type: 'button', click: function() { coreAction('start'); } }, _('Start core')),
					E('button', { 'class': 'cbi-button cbi-button-reset', type: 'button', click: function() { coreAction('restart'); } }, _('Restart core')),
					E('button', { 'class': 'cbi-button cbi-button-negative', type: 'button', click: function() { coreAction('stop'); } }, _('Stop core'))
				])
			]),
			E('div', { 'class': 'cbi-section' }, [
				E('h3', {}, _('One-click join')),
				E('div', { 'class': 'cbi-value' }, [
					E('label', { 'class': 'cbi-value-title' }, _('Invite link')),
					E('div', { 'class': 'cbi-value-field' }, [
						inviteInput,
						E('button', { 'class': 'cbi-button cbi-button-apply', type: 'button', click: function() { importInvite(); } }, _('Import invite and start'))
					])
				]),
				E('p', { 'class': 'cbi-value-description' }, _('The node identity is kept. The imported control config is saved and the core is started or restarted.'))
			]),
			E('div', { 'class': 'cbi-section' }, [
				E('h3', {}, _('Logs')),
				logsBox,
				E('button', { 'class': 'cbi-button cbi-button-action', type: 'button', click: function() { refresh(); } }, _('Refresh'))
			]),
			message
		]);
		this.refresh = refresh;
		refresh();
		return root;
	}
});
