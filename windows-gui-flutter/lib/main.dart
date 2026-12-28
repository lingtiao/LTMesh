import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:tray_manager/tray_manager.dart';
import 'package:window_manager/window_manager.dart';

const Color bg = Color(0xFF080D1A);
const Color sidebarColor = Color(0xFF0E1627);
const Color surface = Color(0xFF111827);
const Color surfaceAlt = Color(0xFF172033);
const Color borderColor = Color(0xFF263247);
const Color textColor = Color(0xFFEAF2FF);
const Color mutedColor = Color(0xFF94A3B8);
const Color accent = Color(0xFF4F8CFF);
const Color green = Color(0xFF22C55E);
const Color red = Color(0xFFEF4444);
const Color orange = Color(0xFFF59E0B);

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await windowManager.ensureInitialized();
  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(1200, 800),
      minimumSize: Size(960, 680),
      center: true,
      title: 'LTMesh',
      backgroundColor: bg,
    ),
    () async {
      await windowManager.show();
      await windowManager.focus();
    },
  );
  runApp(const LtMeshApp());
}

class LtMeshApp extends StatelessWidget {
  const LtMeshApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      debugShowCheckedModeBanner: false,
      title: 'LTMesh',
      theme: ThemeData(
        brightness: Brightness.dark,
        scaffoldBackgroundColor: bg,
        fontFamily: 'Segoe UI',
        colorScheme: const ColorScheme.dark(
          primary: accent,
          secondary: green,
          surface: surface,
          onSurface: textColor,
        ),
        inputDecorationTheme: InputDecorationTheme(
          filled: true,
          fillColor: surface,
          hintStyle: const TextStyle(color: mutedColor),
          labelStyle: const TextStyle(color: mutedColor),
          border: OutlineInputBorder(
            borderRadius: BorderRadius.circular(10),
            borderSide: const BorderSide(color: borderColor),
          ),
          enabledBorder: OutlineInputBorder(
            borderRadius: BorderRadius.circular(10),
            borderSide: const BorderSide(color: borderColor),
          ),
          focusedBorder: OutlineInputBorder(
            borderRadius: BorderRadius.circular(10),
            borderSide: const BorderSide(color: accent),
          ),
        ),
      ),
      home: const ShellPage(),
    );
  }
}

class Instance {
  Instance({
    required this.name,
    required this.port,
    required this.tokenPath,
    required this.configPath,
    required this.stateDir,
    required this.isPrimary,
  });
  final String name;
  final bool isPrimary;
  final String port;
  final String tokenPath;
  final String configPath;
  final String stateDir;

  @override
  String toString() => name;
}

String programData() => Platform.environment['ProgramData'] ?? r'C:\ProgramData';
String programFiles() => Platform.environment['ProgramFiles'] ?? r'C:\Program Files';

List<Instance> loadInstances() {
  final result = <Instance>[];
  final primary = '${programData()}\\ltmesh';
  if (File('$primary\\config.json').existsSync() || File('$primary\\state\\management.token').existsSync()) {
    result.add(Instance(
      name: '主网络',
      port: '7781',
      tokenPath: '$primary\\state\\management.token',
      configPath: '$primary\\config.json',
      stateDir: '$primary\\state',
      isPrimary: true,
    ));
  }
  final networks = Directory('$primary\\networks');
  if (networks.existsSync()) {
    for (final dir in networks.listSync().whereType<Directory>()) {
      final name = dir.path.split(Platform.pathSeparator).last;
      final portFile = File('${dir.path}\\$name.port');
      if (!portFile.existsSync()) continue;
      result.add(Instance(
        name: name,
        port: portFile.readAsStringSync().trim(),
        tokenPath: '$primary\\networks-state\\$name\\management.token',
        configPath: '${dir.path}\\$name.json',
        stateDir: '$primary\\networks-state\\$name',
        isPrimary: false,
      ));
    }
  }
  return result;
}

/// 选出一个未被任何现有实例使用的 TUN 名称（ltmesh0、ltmesh1、...）。
String nextTunName(List<Instance> all) {
  final used = <String>{};
  for (final instance in all) {
    try {
      final raw = File(instance.configPath).readAsStringSync();
      final parsed = jsonDecode(raw);
      if (parsed is Map && parsed['tun'] != null) used.add(parsed['tun'].toString());
    } catch (_) {}
  }
  for (var i = 0; i < 64; i++) {
    final name = 'ltmesh$i';
    if (!used.contains(name)) return name;
  }
  return 'ltmesh${DateTime.now().millisecondsSinceEpoch % 1000}';
}

class ApiClient {
  ApiClient(this.instance) {
    _client.findProxy = (_) => 'DIRECT';
  }
  final Instance instance;
  final HttpClient _client = HttpClient();

  String get _token => File(instance.tokenPath).readAsStringSync().trim();

  Future<Map<String, dynamic>> _request(String method, String path, {String? body, bool confirm = false}) async {
    final request = await _client.openUrl(method, Uri.parse('http://127.0.0.1:${instance.port}$path'));
    request.headers.set('Authorization', 'Bearer $_token');
    request.headers.set('Accept', 'application/json');
    if (method != 'GET') {
      request.headers.set('X-LTmesh-CSRF', '1');
      if (confirm) request.headers.set('X-LTmesh-Confirm', 'true');
      request.headers.contentType = ContentType.json;
      request.write(body ?? '{}');
    }
    final response = await request.close();
    final text = await utf8.decoder.bind(response).join();
    if (response.statusCode < 200 || response.statusCode >= 300) {
      String message = 'HTTP ${response.statusCode}';
      try {
        final parsed = jsonDecode(text);
        if (parsed is Map && parsed['error'] != null) message = parsed['error'].toString();
      } catch (_) {}
      throw Exception(message);
    }
    if (text.trim().isEmpty) return <String, dynamic>{};
    return jsonDecode(text) as Map<String, dynamic>;
  }

  Future<Map<String, dynamic>> status() => _request('GET', '/api/status');
  Future<Map<String, dynamic>> logs() => _request('GET', '/api/logs?level=all&limit=200');
  Future<void> coreAction(String action) => _request('POST', '/api/core/$action', confirm: action != 'start');
  Future<Map<String, dynamic>> config() => _request('GET', '/api/config');
  Future<Map<String, dynamic>> updateConfig(Map<String, dynamic> config) =>
      _request('PUT', '/api/config', body: jsonEncode(config));

  static Future<Map<String, dynamic>> fetchCode(String server, String code) async {
    var base = server.trim();
    if (base.isEmpty) base = 'https://control.lt12138.top';
    if (!base.startsWith('http://') && !base.startsWith('https://')) base = 'https://$base';
    while (base.endsWith('/')) {
      base = base.substring(0, base.length - 1);
    }
    final client = HttpClient();
    client.findProxy = (_) => 'DIRECT';
    try {
      final request = await client.getUrl(Uri.parse('$base/api/join-codes/$code'));
      request.headers.set('Accept', 'application/json');
      final response = await request.close();
      final text = await utf8.decoder.bind(response).join();
      if (response.statusCode != 200) throw Exception('HTTP ${response.statusCode}');
      return jsonDecode(text) as Map<String, dynamic>;
    } finally {
      client.close(force: true);
    }
  }
}

class ShellPage extends StatefulWidget {
  const ShellPage({super.key});
  @override
  State<ShellPage> createState() => _ShellPageState();
}

class _ShellPageState extends State<ShellPage> with WindowListener, TrayListener {
  List<Instance> instances = [];
  Instance? selected;
  String page = 'overview';
  Map<String, dynamic>? status;
  String? error;
  List<Map<String, dynamic>> logs = [];
  bool busy = false;
  bool closeToTray = true;
  bool startupWithWindows = false;
  bool trayReady = false;
  bool quitting = false;
  Timer? timer;

  @override
  void initState() {
    super.initState();
    instances = loadInstances();
    selected = instances.isNotEmpty ? instances.first : null;
    windowManager.addListener(this);
    trayManager.addListener(this);
    windowManager.setPreventClose(true);
    _initTray();
    _ensureStartupScript();
    _loadPrefs();
    refresh();
    timer = Timer.periodic(const Duration(seconds: 5), (_) => refresh(silent: true));
  }

  @override
  void dispose() {
    timer?.cancel();
    windowManager.removeListener(this);
    trayManager.removeListener(this);
    super.dispose();
  }

  Future<void> _ensureStartupScript() async {
    final vbs = '${File(Platform.resolvedExecutable).parent.path}\\ltmesh-startup.vbs';
    if (File(vbs).existsSync()) return;
    try {
      final data = await rootBundle.load('assets/ltmesh-startup.vbs');
      File(vbs).writeAsBytesSync(data.buffer.asUint8List());
    } catch (e) {
      if (mounted) setState(() => error = '无法准备开机自启脚本：$e');
    }
  }

  Future<void> _loadPrefs() async {
    final prefs = await SharedPreferences.getInstance();
    if (!mounted) return;
    setState(() {
      closeToTray = prefs.getBool('close_to_tray') ?? true;
      startupWithWindows = prefs.getBool('startup_with_windows') ?? false;
    });
  }

  Future<bool> _isAdmin() async {
    final result = await Process.run('powershell.exe', [
      '-NoProfile', '-Command',
      '([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)',
    ], runInShell: false);
    return result.stdout.toString().trim().toLowerCase() == 'true';
  }

  Future<void> _setStartupWithWindows(bool enabled) async {
    if (Platform.isWindows && !await _isAdmin()) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('需要以管理员身份启动 LTMesh 才能设置开机自启')));
      return;
    }
    final exe = Platform.resolvedExecutable;
    final appData = Platform.environment['APPDATA'] ?? '';
    final fallback = Platform.environment['USERPROFILE'] ?? '';
    final startupDir = appData.isNotEmpty
        ? '$appData\\Microsoft\\Windows\\Start Menu\\Programs\\Startup'
        : '$fallback\\AppData\\Roaming\\Microsoft\\Windows\\Start Menu\\Programs\\Startup';
    final startupFile = File('$startupDir\\ltmesh-autostart.vbs');
    final legacyShortcut = File('$startupDir\\LTMesh.lnk');
    try {
      if (enabled) {
        Directory(startupDir).createSync(recursive: true);
        final escapedExe = exe.replaceAll('"', '""');
        startupFile.writeAsStringSync(
          'Set shell = CreateObject("WScript.Shell")\r\n'
          'shell.Run """$escapedExe""", 1, False\r\n',
          flush: true,
        );
      } else {
        if (startupFile.existsSync()) startupFile.deleteSync();
      }
      if (legacyShortcut.existsSync()) legacyShortcut.deleteSync();
    } catch (e) {
      if (mounted) setState(() => error = (enabled ? '设置开机自启失败：' : '取消开机自启失败：') + e.toString());
      return;
    }
    setState(() => startupWithWindows = enabled);
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool('startup_with_windows', enabled);
    if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(enabled ? '已设置开机自启（管理员启动）' : '已取消开机自启')));
  }

  Future<void> _initTray() async {
    try {
      await trayManager.setIcon('assets/tray_icon.ico');
      await trayManager.setToolTip('LTMesh');
      await trayManager.setContextMenu(Menu(items: [
        MenuItem(key: 'show', label: '打开 LTMesh'),
        MenuItem.separator(),
        MenuItem(key: 'exit', label: '退出 LTMesh'),
      ]));
      trayReady = true;
    } catch (_) {
      trayReady = false;
    }
  }

  @override
  void onWindowClose() async {
    if (closeToTray && trayReady) {
      await windowManager.hide();
    } else {
      await _quit();
    }
  }

  Future<void> _quit() async {
    if (quitting) return;
    quitting = true;
    try { await trayManager.destroy(); } catch (_) {}
    try { await windowManager.setPreventClose(false); } catch (_) {}
    await windowManager.destroy();
  }

  @override
  void onTrayIconMouseDown() async {
    await windowManager.show();
    await windowManager.focus();
  }

  @override
  void onTrayIconRightMouseDown() async {
    await trayManager.popUpContextMenu();
  }

  @override
  void onTrayMenuItemClick(MenuItem menuItem) async {
    if (menuItem.key == 'exit') {
      await _quit();
    } else {
      await windowManager.show();
      await windowManager.focus();
    }
  }

  Future<void> refresh({bool silent = false}) async {
    final instance = selected;
    if (instance == null || busy) return;
    try {
      final data = await ApiClient(instance).status();
      if (!mounted) return;
      setState(() { status = data; error = null; });
      if (page == 'logs') await refreshLogs();
    } catch (e) {
      if (!mounted) return;
      if (!silent) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    }
  }

  Future<void> refreshLogs() async {
    final instance = selected;
    if (instance == null) return;
    try {
      final data = await ApiClient(instance).logs();
      if (!mounted) return;
      final entries = (data['entries'] as List?) ?? [];
      setState(() => logs = entries.whereType<Map>().map((e) => Map<String, dynamic>.from(e)).toList());
    } catch (e) {
      if (mounted) setState(() => logs = []);
    }
  }

  Future<void> editPreferredIP() async {
    final instance = selected;
    if (instance == null || busy) return;
    final current = (status?['node']?['virtual_ip'] ?? '').toString();
    final controller = TextEditingController(text: current);
    final ip = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: surface,
        title: const Text('设置固定 IP', style: TextStyle(color: textColor)),
        content: TextField(controller: controller, autofocus: true, decoration: const InputDecoration(labelText: '首选虚拟 IP', hintText: '10.242.0.10')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, controller.text.trim()), child: const Text('保存')),
        ],
      ),
    );
    if (ip == null || ip.isEmpty || ip == current) return;
    final parts = ip.split('.');
    final valid = parts.length == 4 && parts.every((part) {
      final n = int.tryParse(part);
      return n != null && n >= 0 && n <= 255 && part == '$n';
    });
    if (!valid) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('请输入有效的 IPv4 地址')));
      return;
    }
    setState(() => busy = true);
    try {
      final view = await ApiClient(instance).config();
      final cfg = Map<String, dynamic>.from((view['config'] as Map?) ?? {});
      cfg['preferred_virtual_ip'] = ip;
      cfg.remove('virtual_ip');
      await ApiClient(instance).updateConfig(cfg);
      final running = ((status?['core'] as Map?)?['running'] == true);
      if (running) await ApiClient(instance).coreAction('restart');
      await refresh();
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('固定 IP 已设置，控制面将按该地址分配')));
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> editLocalName() async {
    final instance = selected;
    if (instance == null || busy) return;
    final current = (status?['node']?['name'] ?? '').toString();
    final controller = TextEditingController(text: current);
    final name = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: surface,
        title: const Text('修改本机名称', style: TextStyle(color: textColor)),
        content: TextField(controller: controller, autofocus: true, decoration: const InputDecoration(labelText: '本机名称', hintText: '例如 windows-BHF')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, controller.text.trim()), child: const Text('保存')),
        ],
      ),
    );
    if (name == null || name.isEmpty || name == current) return;
    if (!RegExp(r'^[A-Za-z0-9_.-]+$').hasMatch(name)) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('名称只能包含字母、数字、点、下划线和短横线')));
      return;
    }
    setState(() => busy = true);
    try {
      final view = await ApiClient(instance).config();
      final cfg = Map<String, dynamic>.from((view['config'] as Map?) ?? {});
      cfg['name'] = name;
      await ApiClient(instance).updateConfig(cfg);
      final running = ((status?['core'] as Map?)?['running'] == true);
      if (running) await ApiClient(instance).coreAction('restart');
      await refresh();
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('本机名称已修改')));
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> deleteNetwork(Instance instance) async {
    if (busy) return;
    final primary = instance.isPrimary;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: surface,
        title: const Text('删除网络实例？', style: TextStyle(color: textColor)),
        content: Text(primary
            ? '将停止并删除主网络实例的配置、身份、状态和计划任务。图形界面本身会保留，其他网络实例不受影响。此操作不可恢复。'
            : '将停止并删除 ${instance.name} 的配置、身份、状态和计划任务。此操作不可恢复。'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
          FilledButton(style: FilledButton.styleFrom(backgroundColor: red), onPressed: () => Navigator.pop(ctx, true), child: const Text('确认删除')),
        ],
      ),
    );
    if (ok != true) return;
    setState(() => busy = true);
    try {
      final script = '${programFiles()}\\ltmesh\\ltmesh-networks.ps1';
      final args = primary ? ['remove-primary'] : ['remove', instance.name];
      final process = await Process.run('powershell.exe', [
        '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', script, ...args,
      ], runInShell: false);
      if (process.exitCode != 0) throw Exception('删除失败：\n${process.stdout}\n${process.stderr}');
      if (!mounted) return;
      final next = loadInstances();
      setState(() {
        instances = next;
        selected = next.isNotEmpty ? next.first : null;
        status = null;
        logs = [];
      });
      await refresh();
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('网络实例已删除')));
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> coreAction(String action) async {
    final instance = selected;
    if (instance == null || busy) return;
    if (action != 'start') {
      final ok = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          backgroundColor: surface,
          title: Text(action == 'stop' ? '停止核心？' : '重启核心？', style: const TextStyle(color: textColor)),
          actions: [
            TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
            FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('确认')),
          ],
        ),
      );
      if (ok != true) return;
    }
    setState(() => busy = true);
    try {
      await ApiClient(instance).coreAction(action);
      await refresh();
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> addNetwork() async {
    final result = await showDialog<AddNetworkResult>(
      context: context,
      builder: (_) => const AddNetworkDialog(),
    );
    if (result == null || !mounted) return;
    setState(() => busy = true);
    String temp = '';
    try {
      final profile = await ApiClient.fetchCode(result.server, result.code);
      String value(String key) => (profile[key] ?? '').toString();
      final control = value('control');
      final controlKey = value('control_key');
      final network = value('network');
      final invite = value('invite');
      if (control.isEmpty || controlKey.isEmpty || network.isEmpty || invite.isEmpty) {
        throw Exception('数字码返回的加入信息不完整');
      }
      final config = <String, dynamic>{
        'name': 'windows-$network',
        'tun': nextTunName(instances),
        'mtu': 1200,
        'udp_listen': '0.0.0.0:0',
        'control': control,
        'control_key': controlKey,
        'network': network,
        'invite': invite,
        'allow_all_services': true,
      };
      if (value('relay').isNotEmpty) {
        config['relay'] = value('relay');
        config['relay_key'] = value('relay_key');
      }
      if (value('rendezvous').isNotEmpty) {
        config['rendezvous'] = value('rendezvous');
        config['server_key'] = value('server_key');
      }
      temp = '${programData()}\\ltmesh\\new-network-${DateTime.now().millisecondsSinceEpoch}.json';
      Directory('${programData()}\\ltmesh').createSync(recursive: true);
      File(temp).writeAsStringSync(jsonEncode(config));
      final script = '${programFiles()}\\ltmesh\\ltmesh-networks.ps1';
      final wintun = '${programData()}\\ltmesh\\wintun.dll';
      if (!File(script).existsSync()) throw Exception('找不到 ltmesh-networks.ps1');
      final process = await Process.run('powershell.exe', [
        '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', script,
        'add', result.name, temp, '-WintunDll', wintun, '-StartNow',
      ], runInShell: false);
      if (process.exitCode != 0) {
        throw Exception('添加网络失败：\n${process.stdout}\n${process.stderr}');
      }
      if (!mounted) return;
      final next = loadInstances();
      setState(() {
        instances = next;
        selected = next.firstWhere((e) => e.name == result.name, orElse: () => next.first);
        page = 'networks';
      });
      await refresh();
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('网络已添加并启动')));
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (temp.isNotEmpty) {
        try { File(temp).deleteSync(); } catch (_) {}
      }
      if (mounted) setState(() => busy = false);
    }
  }

  void selectInstance(Instance instance) {
    if (selected?.name == instance.name) return;
    setState(() {
      selected = instance;
      status = null;
      logs = [];
      error = null;
    });
    refresh();
    if (page == 'logs') refreshLogs();
  }

  Future<void> removeNetwork(Instance instance) async {
    if (instance.name == '主网络') return;
    if (busy) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: surface,
        title: Text('删除网络 ${instance.name}？', style: const TextStyle(color: textColor)),
        content: const Text('将停止并删除该实例的计划任务、配置、身份和状态。此操作不可撤销。', style: TextStyle(color: mutedColor, fontSize: 12)),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
          FilledButton(
            style: FilledButton.styleFrom(backgroundColor: red),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => busy = true);
    try {
      final script = '${programFiles()}\\ltmesh\\ltmesh-networks.ps1';
      if (!File(script).existsSync()) throw Exception('找不到 ltmesh-networks.ps1');
      final process = await Process.run('powershell.exe', [
        '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', script, 'remove', instance.name,
      ], runInShell: false);
      if (process.exitCode != 0) {
        throw Exception('删除网络失败：\n${process.stdout}\n${process.stderr}');
      }
      if (!mounted) return;
      final next = loadInstances();
      setState(() {
        instances = next;
        selected = next.isNotEmpty ? next.first : null;
        status = null;
        logs = [];
      });
      await refresh();
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('已删除网络 ${instance.name}')));
    } catch (e) {
      if (mounted) setState(() => error = e.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  void reloadInstances() {
    final next = loadInstances();
    setState(() {
      instances = next;
      if (selected == null || !next.any((e) => e.name == selected!.name)) {
        selected = next.isNotEmpty ? next.first : null;
      }
    });
    refresh();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Row(
        children: [
          _sidebar(),
          Expanded(child: Column(children: [_header(), Expanded(child: _body())])),
        ],
      ),
    );
  }

  Widget _sidebar() {
    final items = [
      ('overview', Icons.dashboard_outlined, '总览'),
      ('networks', Icons.hub_outlined, '网络'),
      ('services', Icons.dns_outlined, '服务'),
      ('logs', Icons.receipt_long_outlined, '日志'),
      ('settings', Icons.settings_outlined, '设置'),
    ];
    return Container(
      width: 232,
      color: sidebarColor,
      padding: const EdgeInsets.fromLTRB(16, 28, 16, 20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(children: [
            Container(
              width: 42, height: 42,
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(12),
                gradient: const LinearGradient(colors: [Color(0xFF2B6FFF), Color(0xFF22D3EE)]),
              ),
              alignment: Alignment.center,
              child: const Text('LTM', style: TextStyle(fontWeight: FontWeight.w900, color: Colors.white, fontSize: 14)),
            ),
            const SizedBox(width: 12),
            const Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('LTMesh', style: TextStyle(color: textColor, fontSize: 20, fontWeight: FontWeight.w800)),
              Text('P2P overlay', style: TextStyle(color: mutedColor, fontSize: 10)),
            ]),
          ]),
          const SizedBox(height: 42),
          for (final item in items)
            Padding(
              padding: const EdgeInsets.only(bottom: 6),
              child: _navItem(item.$1, item.$2, item.$3),
            ),
          const Spacer(),
          const Text('LOCAL API  ·  127.0.0.1', style: TextStyle(color: Color(0xFF64748B), fontSize: 10, letterSpacing: 0.8)),
        ],
      ),
    );
  }

  Widget _navItem(String key, IconData icon, String label) {
    final active = page == key;
    return Material(
      color: active ? surfaceAlt : Colors.transparent,
      borderRadius: BorderRadius.circular(10),
      child: InkWell(
        borderRadius: BorderRadius.circular(10),
        onTap: () {
          setState(() => page = key);
          if (key == 'logs') refreshLogs();
        },
        child: Container(
          height: 44,
          padding: const EdgeInsets.symmetric(horizontal: 14),
          child: Row(children: [
            Icon(icon, color: active ? accent : mutedColor, size: 20),
            const SizedBox(width: 12),
            Text(label, style: TextStyle(color: active ? textColor : mutedColor, fontWeight: active ? FontWeight.w700 : FontWeight.w500)),
            if (active) ...[const Spacer(), Container(width: 4, height: 18, decoration: BoxDecoration(color: accent, borderRadius: BorderRadius.circular(4)))],
          ]),
        ),
      ),
    );
  }

  Widget _header() {
    final data = status;
    final core = (data?['core'] as Map?) ?? const {};
    final control = (data?['control'] as Map?) ?? const {};
    final running = core['running'] == true;
    final connected = control['connected'] == true;
    return Container(
      height: 78,
      padding: const EdgeInsets.symmetric(horizontal: 28),
      decoration: const BoxDecoration(border: Border(bottom: BorderSide(color: borderColor))),
      child: Row(children: [
        Text(_pageTitle(), style: const TextStyle(color: textColor, fontSize: 24, fontWeight: FontWeight.w800)),
        const SizedBox(width: 28),
        if (instances.isNotEmpty)
          Container(
            height: 38,
            padding: const EdgeInsets.symmetric(horizontal: 12),
            decoration: BoxDecoration(color: surface, borderRadius: BorderRadius.circular(10), border: Border.all(color: borderColor)),
            child: DropdownButtonHideUnderline(
              child: DropdownButton<String>(
                value: selected?.name,
                dropdownColor: surface,
                icon: const Icon(Icons.keyboard_arrow_down, color: mutedColor, size: 18),
                style: const TextStyle(color: textColor, fontSize: 12),
                items: instances.map((e) => DropdownMenuItem(value: e.name, child: Text('${e.name}  ·  :${e.port}'))).toList(),
                onChanged: (name) {
                  final target = instances.firstWhere((e) => e.name == name);
                  selectInstance(target);
                },
              ),
            ),
          ),
        const Spacer(),
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
          decoration: BoxDecoration(color: (running ? green : mutedColor).withValues(alpha: 0.12), borderRadius: BorderRadius.circular(20)),
          child: Row(children: [
            Icon(Icons.circle, size: 8, color: running ? green : mutedColor),
            const SizedBox(width: 7),
            Text(running ? (connected ? '已连接' : '核心运行中') : '未启动', style: TextStyle(color: running ? green : mutedColor, fontSize: 12, fontWeight: FontWeight.w700)),
          ]),
        ),
        const SizedBox(width: 10),
        IconButton(onPressed: busy ? null : () => refresh(), icon: const Icon(Icons.refresh, color: mutedColor), tooltip: '刷新'),
      ]),
    );
  }

  String _pageTitle() {
    switch (page) {
      case 'networks': return '网络';
      case 'services': return '服务';
      case 'logs': return '日志';
      case 'settings': return '设置';
      default: return '总览';
    }
  }

  Widget _body() {
    return SingleChildScrollView(
      padding: const EdgeInsets.all(28),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        if (error != null) _errorBanner(error!),
        _page(),
      ]),
    );
  }

  Widget _errorBanner(String message) {
    return Container(
      margin: const EdgeInsets.only(bottom: 16),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(color: red.withValues(alpha: 0.12), borderRadius: BorderRadius.circular(12), border: Border.all(color: red.withValues(alpha: 0.35))),
      child: Row(children: [
        const Icon(Icons.error_outline, color: red, size: 20),
        const SizedBox(width: 10),
        Expanded(child: SelectableText(message, style: const TextStyle(color: Color(0xFFFCA5A5), fontSize: 12))),
      ]),
    );
  }

  Widget _page() {
    switch (page) {
      case 'networks': return _networksPage();
      case 'services': return _servicesPage();
      case 'logs': return _logsPage();
      case 'settings': return _settingsPage();
      default: return _overviewPage();
    }
  }

  Widget _card({required Widget child, EdgeInsets? padding}) {
    return Container(
      padding: padding ?? const EdgeInsets.all(22),
      decoration: BoxDecoration(color: surface, borderRadius: BorderRadius.circular(18), border: Border.all(color: borderColor)),
      child: child,
    );
  }

  Widget _overviewPage() {
    final data = status;
    final core = (data?['core'] as Map?) ?? const {};
    final control = (data?['control'] as Map?) ?? const {};
    final node = (data?['node'] as Map?) ?? const {};
    final lease = (control['lease'] as Map?) ?? const {};
    final peers = (data?['peers'] as List?) ?? const [];
    final services = (data?['services'] as List?) ?? const [];
    final running = core['running'] == true;
    final connected = control['connected'] == true;
    final virtualIp = (node['virtual_ip'] ?? '').toString();
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      _card(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          Container(width: 46, height: 46, decoration: BoxDecoration(color: green.withValues(alpha: 0.12), borderRadius: BorderRadius.circular(14)), child: Icon(running ? Icons.shield : Icons.shield_outlined, color: running ? green : mutedColor, size: 26)),
          const SizedBox(width: 14),
          Expanded(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(running ? '组网已启动' : '组网未启动', style: const TextStyle(color: textColor, fontSize: 20, fontWeight: FontWeight.w800)),
            const SizedBox(height: 4),
            Text(connected ? '控制面已连接 · ${control['network'] ?? ''}' : (control['enabled'] == true ? '控制面未连接' : '控制面未启用'), style: const TextStyle(color: mutedColor, fontSize: 12)),
          ])),
          Column(crossAxisAlignment: CrossAxisAlignment.end, children: [
            Text(virtualIp.isEmpty ? '—' : virtualIp, style: const TextStyle(color: textColor, fontSize: 18, fontWeight: FontWeight.w700)),
            const SizedBox(height: 4),
            Row(mainAxisSize: MainAxisSize.min, children: [
              Text('本机：${(node['name'] ?? '—')}', style: const TextStyle(color: mutedColor, fontSize: 11)),
              const SizedBox(width: 4),
              IconButton(onPressed: busy ? null : editLocalName, padding: EdgeInsets.zero, constraints: const BoxConstraints(), icon: const Icon(Icons.edit_outlined, color: mutedColor, size: 15), tooltip: '修改本机名称'),
              IconButton(onPressed: busy ? null : editPreferredIP, padding: EdgeInsets.zero, constraints: const BoxConstraints(), icon: const Icon(Icons.lock_outline, color: mutedColor, size: 15), tooltip: '设置固定 IP'),
            ]),
          ]),
        ]),
        const SizedBox(height: 22),
        Row(children: [
          Expanded(child: _metric('控制面', connected ? '已连接' : '未连接', connected ? green : mutedColor)),
          const SizedBox(width: 12),
          Expanded(child: _metric('对端', '${peers.where((p) => p is Map && p['connected'] == true).length} / ${peers.length}', accent)),
          const SizedBox(width: 12),
          Expanded(child: _metric('服务', '${services.length}', accent)),
          const SizedBox(width: 12),
          Expanded(child: _metric('租约', lease['remaining_seconds'] == null ? '—' : '${lease['remaining_seconds']}s', orange)),
        ]),
        const SizedBox(height: 22),
        Row(children: [
          FilledButton.icon(onPressed: busy || running ? null : () => coreAction('start'), icon: const Icon(Icons.power_settings_new, size: 18), label: const Text('连接'), style: FilledButton.styleFrom(backgroundColor: green, foregroundColor: Colors.black, padding: const EdgeInsets.symmetric(horizontal: 22, vertical: 14))),
          const SizedBox(width: 10),
          OutlinedButton.icon(onPressed: busy || !running ? null : () => coreAction('stop'), icon: const Icon(Icons.link_off, size: 18), label: const Text('断开'), style: OutlinedButton.styleFrom(foregroundColor: red, side: BorderSide(color: red.withValues(alpha: 0.5)), padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 14))),
          const SizedBox(width: 10),
          OutlinedButton.icon(onPressed: busy || !running ? null : () => coreAction('restart'), icon: const Icon(Icons.restart_alt, size: 18), label: const Text('重启'), style: OutlinedButton.styleFrom(foregroundColor: textColor, side: const BorderSide(color: borderColor), padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 14))),
        ]),
      ])),
      const SizedBox(height: 18),
      _card(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const Text('对端', style: TextStyle(color: textColor, fontSize: 16, fontWeight: FontWeight.w800)),
        const SizedBox(height: 14),
        if (peers.isEmpty) const Text('暂无对端', style: TextStyle(color: mutedColor, fontSize: 13)),
        for (final raw in peers) _peerRow(Map<String, dynamic>.from(raw as Map)),
      ])),
    ]);
  }

  Widget _metric(String label, String value, Color color) {
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(color: surfaceAlt, borderRadius: BorderRadius.circular(12)),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text(label, style: const TextStyle(color: mutedColor, fontSize: 11)),
        const SizedBox(height: 6),
        Text(value, style: TextStyle(color: color, fontSize: 15, fontWeight: FontWeight.w800)),
      ]),
    );
  }

  Widget _peerRow(Map<String, dynamic> peer) {
    final online = peer['connected'] == true;
    final path = (peer['path'] ?? '').toString();
    return Container(
      margin: const EdgeInsets.only(bottom: 8),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
      decoration: BoxDecoration(color: surfaceAlt, borderRadius: BorderRadius.circular(12)),
      child: Row(children: [
        Icon(Icons.circle, size: 9, color: online ? green : mutedColor),
        const SizedBox(width: 10),
        Expanded(child: Text((peer['name'] ?? '—').toString(), style: const TextStyle(color: textColor, fontSize: 13, fontWeight: FontWeight.w600))),
        Text((peer['virtual_ip'] ?? '—').toString(), style: const TextStyle(color: mutedColor, fontSize: 12)),
        const SizedBox(width: 18),
        Text(online ? (path.isEmpty ? '在线' : path) : '离线', style: TextStyle(color: online ? green : mutedColor, fontSize: 12)),
      ]),
    );
  }

  Widget _networksPage() {
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      _card(child: Row(children: [
        const Expanded(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('网络实例', style: TextStyle(color: textColor, fontSize: 18, fontWeight: FontWeight.w800)),
          SizedBox(height: 6),
          Text('同一台 Windows 可同时运行多个独立网络；每个实例使用不同 TUN、身份和管理端口。', style: TextStyle(color: mutedColor, fontSize: 12)),
        ])),
        IconButton(onPressed: busy ? null : reloadInstances, icon: const Icon(Icons.refresh, color: mutedColor), tooltip: '刷新实例列表'),
        const SizedBox(width: 4),
        FilledButton.icon(onPressed: busy ? null : addNetwork, icon: const Icon(Icons.add, size: 18), label: const Text('添加网络'), style: FilledButton.styleFrom(backgroundColor: accent, foregroundColor: Colors.white)),
      ])),
      const SizedBox(height: 18),
      for (final instance in instances)
        Padding(
          padding: const EdgeInsets.only(bottom: 18),
          child: Material(
            color: surface,
            borderRadius: BorderRadius.circular(18),
            child: InkWell(
              borderRadius: BorderRadius.circular(18),
              onTap: () => selectInstance(instance),
              child: Container(
                padding: const EdgeInsets.all(18),
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(18),
                  border: Border.all(color: selected?.name == instance.name ? accent : borderColor),
                ),
                child: Row(children: [
                  Container(width: 40, height: 40, decoration: BoxDecoration(color: accent.withValues(alpha: 0.12), borderRadius: BorderRadius.circular(12)), child: const Icon(Icons.hub, color: accent, size: 21)),
                  const SizedBox(width: 14),
                  Expanded(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                    Text(instance.name, style: const TextStyle(color: textColor, fontSize: 14, fontWeight: FontWeight.w700)),
                    const SizedBox(height: 4),
                    Text('127.0.0.1:${instance.port}  ·  ${instance.configPath}', style: const TextStyle(color: mutedColor, fontSize: 11), overflow: TextOverflow.ellipsis),
                  ])),
                  if (selected?.name == instance.name) const Padding(
                    padding: EdgeInsets.only(right: 8),
                    child: Icon(Icons.check_circle, color: green, size: 20),
                  ),
                  if (instance.name != '主网络')
                    IconButton(
                      tooltip: '删除网络',
                      onPressed: busy ? null : () => removeNetwork(instance),
                      icon: Icon(Icons.delete_outline, color: red.withValues(alpha: 0.85), size: 20),
                    ),
                ]),
              ),
            ),
          ),
        ),
    ]);
  }

  Widget _servicesPage() {
    final services = (status?['services'] as List?) ?? const [];
    return _card(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      const Text('服务与端口', style: TextStyle(color: textColor, fontSize: 18, fontWeight: FontWeight.w800)),
      const SizedBox(height: 8),
      const Text('默认组网内授权 peer 可访问本机所有 TCP/UDP 端口；设置 allow_all_services=false 可恢复服务白名单。', style: TextStyle(color: mutedColor, fontSize: 12)),
      const SizedBox(height: 18),
      if (services.isEmpty) const Text('当前未发布独立服务；端口访问默认开放。', style: TextStyle(color: mutedColor, fontSize: 13)),
      for (final raw in services) _serviceRow(Map<String, dynamic>.from(raw as Map)),
    ]));
  }

  Widget _serviceRow(Map<String, dynamic> service) {
    return Container(
      margin: const EdgeInsets.only(bottom: 8),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
      decoration: BoxDecoration(color: surfaceAlt, borderRadius: BorderRadius.circular(12)),
      child: Row(children: [
        const Icon(Icons.lan_outlined, color: accent, size: 18),
        const SizedBox(width: 10),
        Expanded(child: Text((service['name'] ?? '—').toString(), style: const TextStyle(color: textColor, fontSize: 13, fontWeight: FontWeight.w600))),
        Text('${service['protocol']}/${service['port']}', style: const TextStyle(color: mutedColor, fontSize: 12)),
      ]),
    );
  }

  Widget _logsPage() {
    return _card(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Row(children: [
        const Text('节点日志', style: TextStyle(color: textColor, fontSize: 18, fontWeight: FontWeight.w800)),
        const Spacer(),
        TextButton.icon(onPressed: refreshLogs, icon: const Icon(Icons.refresh, size: 16), label: const Text('刷新日志')),
      ]),
      const SizedBox(height: 12),
      Container(
        height: 480,
        width: double.infinity,
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(color: const Color(0xFF0B1220), borderRadius: BorderRadius.circular(12), border: Border.all(color: borderColor)),
        child: SingleChildScrollView(
          child: SelectableText(
            logs.isEmpty ? '暂无日志' : logs.map((e) => '${e['time'] ?? ''}  ${e['level'] ?? ''}  ${e['message'] ?? e['line'] ?? ''}').join('\n'),
            style: const TextStyle(color: Color(0xFFCBD5E1), fontSize: 11.5, fontFamily: 'Consolas', height: 1.6),
          ),
        ),
      ),
    ]));
  }

  Widget _settingsPage() {
    final instance = selected;
    if (instance == null) return const SizedBox();
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      _card(child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const Text('本机管理', style: TextStyle(color: textColor, fontSize: 18, fontWeight: FontWeight.w800)),
        const SizedBox(height: 18),
        _settingRow('本机名称', ((status?['node']?['name'] ?? '—').toString())),
        _settingRow('固定 IP', ((status?['node']?['virtual_ip'] ?? '—').toString())),
        Row(children: [
          Expanded(child: OutlinedButton.icon(onPressed: busy ? null : editPreferredIP, icon: const Icon(Icons.lock_outline, size: 16), label: const Text('设置固定 IP'))),
        ]),
        _settingRow('管理 API', 'http://127.0.0.1:${instance.port}/'),
        _settingRow('管理 token', instance.tokenPath),
        _settingRow('配置文件', instance.configPath),
        _settingRow('状态目录', instance.stateDir),
        _settingRow('Wintun DLL', '${programData()}\\ltmesh\\wintun.dll'),
        const SizedBox(height: 4),
        SwitchListTile(
          contentPadding: EdgeInsets.zero,
          title: const Text('开机自启动 LTMesh GUI', style: TextStyle(color: textColor, fontSize: 13, fontWeight: FontWeight.w600)),
          subtitle: const Text('登录 Windows 后自动以管理员权限启动图形界面（UAC 可能需要确认）。', style: TextStyle(color: mutedColor, fontSize: 11)),
          value: startupWithWindows,
          activeThumbColor: accent,
          onChanged: busy ? null : (value) => _setStartupWithWindows(value),
        ),
        SwitchListTile(
          contentPadding: EdgeInsets.zero,
          title: const Text('关闭窗口时最小化到托盘', style: TextStyle(color: textColor, fontSize: 13, fontWeight: FontWeight.w600)),
          subtitle: const Text('关闭主窗口后继续后台运行；从托盘菜单“退出 LTMesh”才真正退出。', style: TextStyle(color: mutedColor, fontSize: 11)),
          value: closeToTray,
          activeThumbColor: accent,
          onChanged: (value) async {
            setState(() => closeToTray = value);
            final prefs = await SharedPreferences.getInstance();
            await prefs.setBool('close_to_tray', value);
          },
        ),
      ])),
      const SizedBox(height: 18),
      _card(child: const Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('技术栈', style: TextStyle(color: textColor, fontSize: 16, fontWeight: FontWeight.w800)),
        SizedBox(height: 10),
        Text('Flutter 桌面端 + 原生 Windows runner；界面直接调用本机管理 API，不加载网页。', style: TextStyle(color: mutedColor, fontSize: 12)),
      ])),
    ]);
  }

  Widget _settingRow(String label, String value) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 14),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(width: 110, child: Text(label, style: const TextStyle(color: mutedColor, fontSize: 12))),
        Expanded(child: SelectableText(value, style: const TextStyle(color: textColor, fontSize: 12, fontFamily: 'Consolas'))),
      ]),
    );
  }
}

class AddNetworkResult {
  const AddNetworkResult(this.name, this.code, this.server);
  final String name;
  final String code;
  final String server;
}

class AddNetworkDialog extends StatefulWidget {
  const AddNetworkDialog({super.key});
  @override
  State<AddNetworkDialog> createState() => _AddNetworkDialogState();
}

class _AddNetworkDialogState extends State<AddNetworkDialog> {
  final nameController = TextEditingController(text: 'net2');
  final codeController = TextEditingController();
  final serverController = TextEditingController(text: 'https://control.lt12138.top');
  String? error;
  bool loading = false;

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      backgroundColor: surface,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(18)),
      title: const Text('数字码添加网络', style: TextStyle(color: textColor, fontWeight: FontWeight.w800)),
      content: SizedBox(
        width: 420,
        child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          const Text('输入 10 位加入码即可添加并连接，无需复制长邀请链接。', style: TextStyle(color: mutedColor, fontSize: 12)),
          const SizedBox(height: 18),
          TextField(controller: nameController, decoration: const InputDecoration(labelText: '网络名称', hintText: 'net2')),
          const SizedBox(height: 12),
          TextField(controller: codeController, keyboardType: TextInputType.number, maxLength: 10, decoration: const InputDecoration(labelText: '10 位数字加入码', counterText: '')),
          const SizedBox(height: 12),
          TextField(controller: serverController, decoration: const InputDecoration(labelText: '控制面服务器')),
          if (error != null) ...[
            const SizedBox(height: 12),
            Text(error!, style: const TextStyle(color: red, fontSize: 12)),
          ],
        ]),
      ),
      actions: [
        TextButton(onPressed: loading ? null : () => Navigator.pop(context), child: const Text('取消')),
        FilledButton(
          onPressed: loading ? null : _submit,
          child: loading ? const SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2)) : const Text('添加并连接'),
        ),
      ],
    );
  }

  Future<void> _submit() async {
    final name = nameController.text.trim();
    final code = codeController.text.trim();
    final server = serverController.text.trim();
    if (!RegExp(r'^[A-Za-z0-9_-]+$').hasMatch(name)) {
      setState(() => error = '网络名称只能包含字母、数字、下划线和短横线');
      return;
    }
    if (!RegExp(r'^\d{10}$').hasMatch(code)) {
      setState(() => error = '请输入 10 位数字加入码');
      return;
    }
    setState(() { loading = true; error = null; });
    try {
      await ApiClient.fetchCode(server, code);
      if (!mounted) return;
      Navigator.pop(context, AddNetworkResult(name, code, server));
    } catch (e) {
      if (!mounted) return;
      setState(() {
        loading = false;
        error = '数字码查询失败：${e.toString().replaceFirst('Exception: ', '')}';
      });
    }
  }
}
