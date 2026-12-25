'use strict';
'require view';
'require fs';
'require ui';

var HELPER = '/usr/libexec/ltmesh-luci';
var JOIN_PATH = '/tmp/ltmesh-luci-join.json';

// Keep untrusted values out of LuCI's HTML string renderer.
function text(value) {
	return document.createTextNode(value == null || value === '' ? '—' : String(value));
}

function redact(value) {
	return String(value || '')
		.replace(/ltmesh:\/\/join\S*|\bbearer\s+\S+|\b[a-f0-9]{64}\b/gi, '[REDACTED]')
		.replace(/\b(?:invite|profile|authorization|token|password|secret|(?:private|session|e2e)[_-]?key)\b["']?\s*[:=]\s*[^\r\n]*/gi, '[REDACTED]');
}

function button(label, kind, action) {
	return E('button', { type: 'button', 'class': 'cbi-button cbi-button-' + kind, click: action }, label);
}

function actions(items) {
	return E('div', { style: 'display:flex;flex-wrap:wrap;gap:.6em;align-items:center;margin:.7em 0' }, items);
}

function section(title, contents) {
	return E('div', { 'class': 'cbi-section', style: 'min-width:0;overflow-wrap:anywhere' }, [E('h3', {}, title)].concat(contents));
}

function field(label, value) {
	return E('div', { 'class': 'cbi-value' }, [
		E('div', { 'class': 'cbi-value-title' }, text(label)),
		E('div', { 'class': 'cbi-value-field', style: 'min-width:0;white-space:normal;overflow-wrap:anywhere' }, text(value))
	]);
}

function collection(title, items, empty, describe) {
	return section(title + ' (' + items.length + ')', items.length ? items.map(function(item) {
		return field(item.name, describe(item));
	}) : [E('p', { 'class': 'cbi-section-descr' }, empty)]);
}

function run(args) {
	return fs.exec(HELPER, args).then(function(result) {
		if (!result || result.code !== 0)
			throw new Error(_('Local helper failed. Check the node service and its configuration.'));
		return result.stdout;
	}, function() {
		throw new Error(_('LuCI RPC unavailable. Check your session and permissions.'));
	});
}

function notice(box, message, error) {
	box.className = message ? 'alert-message ' + (error ? 'warning' : 'notice') : '';
	box.textContent = message;
}

return view.extend({
	handleSaveApply: null,
	handleSave: null,
	handleReset: null,

	render: function() {
		var busy = false;
		var message = E('div', { role: 'status' });
		var status = E('div', {}, _('Loading…'));
		var logMessage = E('div', { role: 'status' });
		var logs = E('textarea', {
			readonly: 'readonly', rows: 12, wrap: 'soft', 'aria-label': _('Redacted logs'),
			style: 'width:100%;box-sizing:border-box;overflow:auto;resize:vertical;font-family:monospace'
		});
		var invite = E('input', {
			id: 'ltmesh-invite', type: 'password', autocomplete: 'off', spellcheck: 'false',
			style: 'width:100%;box-sizing:border-box', placeholder: 'ltmesh://join?profile=…'
		});

		function showStatus(data) {
			var node = data.node, core = data.core, control = data.control;
			var lease = control.lease || {};
			var summary = section(_('Node status'), [
				field(_('Core'), core.running ? _('Running') : _('Stopped')),
				field(_('Node'), node.name), field(_('Version'), data.version),
				field(_('Virtual IP'), node.virtual_ip || lease.virtual_ip),
				field(_('Public key'), data.identity && data.identity.public_key),
				actions([
					button(_('Start core'), 'apply', function() { coreAction('start'); }),
					button(_('Restart core'), 'action', function() { coreAction('restart'); }),
					button(_('Stop core'), 'negative', function() { coreAction('stop'); })
				])
			]);
			var network = section(_('Control & lease'), [
				field(_('Control'), control.connected ? _('Connected') : control.enabled ? _('Disconnected') : _('Disabled')),
				field(_('Network'), control.network || lease.network), field(_('Lease IP'), lease.virtual_ip),
				field(_('Remaining (seconds)'), lease.remaining_seconds), field(_('Expires'), lease.expires_at)
			]);
			var warning = E('div', { role: 'alert' });
			if (!node.config_exists)
				notice(warning, _('No configuration yet. Import an invite to join a network.'), false);
			else if (node.config_error || core.last_error)
				notice(warning, redact(node.config_error || core.last_error), true);
			else if (core.running && control.enabled && !control.connected)
				notice(warning, _('Control is disconnected. Refresh to check the current lease.'), true);

			var details = [warning, E('div', {
				style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,30rem),1fr));gap:1em'
			}, [summary, network]),
			collection(_('Peers'), data.peers || [], _('No peers.'), function(peer) {
				return [peer.connected ? _('Connected') : _('Offline'), peer.virtual_ip || '—',
					_('Path') + ': ' + (peer.path || '—'),
					_('Relay') + ': ' + (peer.force_relay ? _('Forced') : peer.relay_allowed ? _('Allowed') : _('Disabled')),
					(peer.lan_routes || []).join(', ')].filter(Boolean).join(' · ');
			}),
			collection(_('Published services'), data.services || [], _('No published services.'), function(service) {
				return service.protocol + '/' + service.port + ' · ' + _('Allowed peers') + ': ' + (service.allowed_peers || []).length;
			}),
			collection(_('LAN routes'), data.lan_routes || [], _('No published LAN routes.'), function(route) {
				return route.cidr + ' · ' + (route.masquerade ? _('Masquerading enabled') : _('Masquerading disabled')) +
					' · ' + _('Allowed peers') + ': ' + (route.allowed_peers || []).length;
			})];
			status.replaceChildren.apply(status, details);
		}

		function refresh() {
			return Promise.all([
				run(['status']).then(JSON.parse).then(showStatus).catch(function(err) {
					status.replaceChildren(E('p', { 'class': 'alert-message warning', role: 'alert' },
						text(_('Status unavailable.') + ' ' + (err.constructor === Error ? err.message : _('Invalid response.')))));
				}),
				run(['logs', '200']).then(JSON.parse).then(function(data) {
					logs.value = (data.entries || []).map(function(entry) {
						return redact([entry.time, entry.level, entry.message].join(' '));
					}).join('\n');
					logs.scrollTop = logs.scrollHeight;
					notice(logMessage, logs.value ? '' : _('No log entries.'), false);
				}).catch(function() {
					logs.value = '';
					notice(logMessage, _('Logs unavailable. Check LuCI RPC and the node service.'), true);
				})
			]);
		}

		function execute(operation, success) {
			if (busy) return;
			busy = true;
			invite.disabled = true;
			root.querySelectorAll('button').forEach(function(b) { b.disabled = true; });
			notice(message, _('Please wait…'), false);
			return Promise.resolve().then(operation).then(function() {
				notice(message, success, false);
			}, function(err) {
				notice(message, err.message, true);
			}).then(refresh).finally(function() {
				busy = false;
				invite.disabled = false;
				root.querySelectorAll('button').forEach(function(b) { b.disabled = false; });
			});
		}

		function confirmAction(title, description, kind, operation, success) {
			if (busy) return;
			ui.showModal(title, [
				E('p', {}, description),
				E('div', { 'class': 'right' }, [
					button(_('Cancel'), 'neutral', function() { ui.hideModal(); }), ' ',
					button(title, kind, function() {
						ui.hideModal();
						execute(operation, success);
					})
				])
			]);
		}

		function coreAction(name) {
			var title = { start: _('Start core'), stop: _('Stop core'), restart: _('Restart core') }[name];
			confirmAction(title, name === 'start' ? _('Start the core with the saved configuration?') :
				_('This interrupts active mesh connections. Continue?'), name === 'stop' ? 'negative' : 'apply',
				function() { return run([name]); }, title + ': ' + _('Request accepted.'));
		}

		function importInvite() {
			var link = invite.value.trim();
			if (!/^ltmesh:\/\/join\?\S+$/.test(link)) {
				notice(message, _('Paste a valid ltmesh://join link first.'), true);
				invite.focus();
				return;
			}
			confirmAction(_('Import invite and start'), _('Replace the current control configuration and restart the core? Active connections may be interrupted.'), 'apply', function() {
				return fs.write(JOIN_PATH, JSON.stringify({ link: link }), 384).catch(function() {
					throw new Error(_('LuCI could not write the invite. Check RPC permissions.'));
				}).then(function() {
					return run(['import-file', JOIN_PATH]);
				}).then(function() { invite.value = ''; });
			}, _('Invite imported. Core start requested.'));
		}

		function copyLogs() {
			if (!logs.value) return;
			function manual() {
				logs.focus();
				logs.select();
				notice(logMessage, _('Logs selected. Use your device’s Copy command.'), false);
			}
			if (!navigator.clipboard) return manual();
			navigator.clipboard.writeText(logs.value).then(function() {
				notice(logMessage, _('Logs copied.'), false);
			}, manual);
		}

		var root = E('div', { 'class': 'cbi-map', id: 'ltmesh' }, [
			E('h2', {}, _('ltmesh')),
			section(_('One-click join'), [
				E('p', { 'class': 'cbi-section-descr' }, _('Import replaces the control configuration and starts or restarts the core. The node identity is kept.')),
				E('label', { 'for': 'ltmesh-invite' }, _('Invite link')), invite,
				actions([button(_('Import invite and start'), 'apply', importInvite),
					button(_('Refresh'), 'action', function() { execute(function() {}, ''); })]), message
			]), status,
			section(_('Logs'), [E('p', { 'class': 'cbi-section-descr' }, _('Latest 200 entries · redacted')),
				logs, actions([button(_('Copy logs'), 'action', copyLogs), logMessage])])
		]);
		execute(function() {}, '');
		return root;
	}
});
