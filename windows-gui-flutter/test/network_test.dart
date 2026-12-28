import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:ltmesh_gui/main.dart';

void main() {
  group('nextTunName', () {
    late Directory tmp;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('ltmesh-gui-test-');
    });

    tearDown(() {
      tmp.deleteSync(recursive: true);
    });

    Instance instance(String name, String tun) {
      final file = File('${tmp.path}\\$name.json');
      if (tun.isNotEmpty) {
        file.writeAsStringSync(jsonEncode({'tun': tun}));
      }
      return Instance(
        name: name,
        port: '7790',
        tokenPath: '${tmp.path}\\$name.token',
        configPath: file.path,
        stateDir: '${tmp.path}\\$name-state',
        isPrimary: false,
      );
    }

    test('skips tun names already in use', () {
      final all = [
        instance('primary', 'ltmesh0'),
        instance('net2', 'ltmesh1'),
      ];
      expect(nextTunName(all), 'ltmesh2');
    });

    test('fills a gap after an instance is deleted', () {
      final all = [
        instance('primary', 'ltmesh0'),
        instance('net3', 'ltmesh2'),
      ];
      expect(nextTunName(all), 'ltmesh1');
    });

    test('ignores missing or invalid config files', () {
      final all = [
        instance('primary', ''),
        instance('broken', ''),
        instance('net2', 'ltmesh2'),
      ];
      expect(nextTunName(all), 'ltmesh0');
    });
  });
}
