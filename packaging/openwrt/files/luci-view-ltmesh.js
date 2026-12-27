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
			throw new Error(_('本机 helper 失败，请检查节点服务及其配置。'));
		return result.stdout;
	}, function() {
		throw new Error(_('LuCI RPC 不可用，请检查登录会话和权限。'));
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
		var status = E('div', {}, _('加载中…'));
		var logMessage = E('div', { role: 'status' });
		var logs = E('textarea', {
			readonly: 'readonly', rows: 12, wrap: 'soft', 'aria-label': _('已脱敏日志'),
			style: 'width:100%;box-sizing:border-box;overflow:auto;resize:vertical;font-family:monospace'
		});
		var invite = E('input', {
			id: 'ltmesh-invite', type: 'password', autocomplete: 'off', spellcheck: 'false',
			style: 'width:100%;box-sizing:border-box', placeholder: 'ltmesh://join?profile=…'
		});

		function showStatus(data) {
			var node = data.node, core = data.core, control = data.control;
			var lease = control.lease || {};
			var summary = section(_('节点状态'), [
				field(_('核心'), core.running ? _('运行中') : _('已停止')),
				field(_('节点'), node.name), field(_('版本'), data.version),
				field(_('虚拟 IP'), node.virtual_ip || lease.virtual_ip),
				field(_('公钥'), data.identity && data.identity.public_key),
				actions([
					button(_('启动核心'), 'apply', function() { coreAction('start'); }),
					button(_('重启核心'), 'action', function() { coreAction('restart'); }),
					button(_('停止核心'), 'negative', function() { coreAction('stop'); })
				])
			]);
			var network = section(_('控制面与租约'), [
				field(_('控制面'), control.connected ? _('已连接') : control.enabled ? _('未连接') : _('未启用')),
				field(_('网络'), control.network || lease.network), field(_('租约 IP'), lease.virtual_ip),
				field(_('剩余时间（秒）'), lease.remaining_seconds), field(_('过期时间'), lease.expires_at)
			]);
			var warning = E('div', { role: 'alert' });
			if (!node.config_exists)
				notice(warning, _('尚无配置。导入邀请即可加入网络。'), false);
			else if (node.config_error || core.last_error)
				notice(warning, redact(node.config_error || core.last_error), true);
			else if (core.running && control.enabled && !control.connected)
				notice(warning, _('控制面未连接。请刷新以检查当前租约。'), true);

			var details = [warning, E('div', {
				style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,30rem),1fr));gap:1em'
			}, [summary, network]),
			collection(_('对端'), data.peers || [], _('暂无对端。'), function(peer) {
				return [peer.connected ? _('已连接') : _('离线'), peer.virtual_ip || '—',
					_('路径') + ': ' + (peer.path || '—'),
					_('中继') + ': ' + (peer.force_relay ? _('强制') : peer.relay_allowed ? _('允许') : _('未启用')),
					(peer.lan_routes || []).join(', ')].filter(Boolean).join(' · ');
			}),
			collection(_('已发布服务'), data.services || [], _('暂无已发布服务。'), function(service) {
				return service.protocol + '/' + service.port + ' · ' + _('允许的对端') + ': ' + (service.allowed_peers || []).length;
			}),
			collection(_('LAN 路由'), data.lan_routes || [], _('暂无已发布 LAN 路由。'), function(route) {
				return route.cidr + ' · ' + (route.masquerade ? _('已启用 NAT 伪装') : _('未启用 NAT 伪装')) +
					' · ' + _('允许的对端') + ': ' + (route.allowed_peers || []).length;
			})];
			status.replaceChildren.apply(status, details);
		}

		function refresh() {
			return Promise.all([
				run(['status']).then(JSON.parse).then(showStatus).catch(function(err) {
					status.replaceChildren(E('p', { 'class': 'alert-message warning', role: 'alert' },
						text(_('状态不可用。') + ' ' + (err.constructor === Error ? err.message : _('响应无效。')))));
				}),
				run(['logs', '200']).then(JSON.parse).then(function(data) {
					logs.value = (data.entries || []).map(function(entry) {
						return redact([entry.time, entry.level, entry.message].join(' '));
					}).join('\n');
					logs.scrollTop = logs.scrollHeight;
					notice(logMessage, logs.value ? '' : _('暂无日志。'), false);
				}).catch(function() {
					logs.value = '';
					notice(logMessage, _('日志不可用，请检查 LuCI RPC 和节点服务。'), true);
				})
			]);
		}

		function execute(operation, success) {
			if (busy) return;
			busy = true;
			invite.disabled = true;
			root.querySelectorAll('button').forEach(function(b) { b.disabled = true; });
			notice(message, _('请稍候…'), false);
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
					button(_('取消'), 'neutral', function() { ui.hideModal(); }), ' ',
					button(title, kind, function() {
						ui.hideModal();
						execute(operation, success);
					})
				])
			]);
		}

		function coreAction(name) {
			var title = { start: _('启动核心'), stop: _('停止核心'), restart: _('重启核心') }[name];
			confirmAction(title, name === 'start' ? _('使用已保存的配置启动核心？') :
				_('这会中断当前 Mesh 连接，是否继续？'), name === 'stop' ? 'negative' : 'apply',
				function() { return run([name]); }, title + ': ' + _('请求已接受。'));
		}

		function importInvite() {
			var link = invite.value.trim();
			if (!/^ltmesh:\/\/join\?\S+$/.test(link)) {
				notice(message, _('请先粘贴有效的 LTMesh 邀请链接。'), true);
				invite.focus();
				return;
			}
			confirmAction(_('导入邀请并启动'), _('替换当前控制面配置并重启核心？当前连接可能会中断。'), 'apply', function() {
				return fs.write(JOIN_PATH, JSON.stringify({ link: link }), 384).catch(function() {
					throw new Error(_('LuCI 无法写入邀请，请检查 RPC 权限。'));
				}).then(function() {
					return run(['import-file', JOIN_PATH]);
				}).then(function() { invite.value = ''; });
			}, _('邀请已导入，已请求启动核心。'));
		}

		function copyLogs() {
			if (!logs.value) return;
			function manual() {
				logs.focus();
				logs.select();
				notice(logMessage, _('已选中日志，请使用设备的复制命令。'), false);
			}
			if (!navigator.clipboard) return manual();
			navigator.clipboard.writeText(logs.value).then(function() {
				notice(logMessage, _('日志已复制。'), false);
			}, manual);
		}

		var root = E('div', { 'class': 'cbi-map', id: 'ltmesh' }, [
			E('h2', {}, [E('img', {src: '/luci-static/resources/ltmesh-logo.svg', alt: '', style: 'width:32px;height:32px;border-radius:8px;vertical-align:middle;margin-right:8px'}), 'LTMesh']),
			section(_('一键加入'), [
				E('p', { 'class': 'cbi-section-descr' }, _('导入会替换控制面配置并启动或重启核心，节点身份保持不变。')),
				E('label', { 'for': 'ltmesh-invite' }, _('邀请链接')), invite,
				actions([button(_('导入邀请并启动'), 'apply', importInvite),
					button(_('刷新'), 'action', function() { execute(function() {}, ''); })]), message
			]), status,
			section(_('日志'), [E('p', { 'class': 'cbi-section-descr' }, _('最近 200 条 · 已脱敏')),
				logs, actions([button(_('复制日志'), 'action', copyLogs), logMessage])])
		]);
		execute(function() {}, '');
		return root;
	}
});
