import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:javdb_app/api/sync_models.dart';
import 'package:javdb_app/services/history.dart';
import 'package:javdb_app/services/sync_data.dart';

HistoryEntry _entry(String id, int viewedAt, {int seconds = 0}) => HistoryEntry(
      id: id,
      number: id.toUpperCase(),
      title: 'title-$id',
      cover: 'cover-$id',
      viewedAt: viewedAt,
      watchSeconds: seconds,
    );

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
  });

  group('diffHistory', () {
    test('首次同步上传全部历史，快照时间取 viewedAt', () {
      final diff = SyncData.diffHistory(
        [_entry('a', 1000), _entry('b', 2000)],
        const {},
        const {},
        first: true,
      );
      expect(diff.records, hasLength(2));
      expect(diff.historySeed['a']!.t, 1000);
      expect(diff.historySeed['b']!.t, 2000);
    });

    test('快照一致时不再上传', () {
      final local = [_entry('a', 1000)];
      final first = SyncData.diffHistory(local, const {}, const {});
      final second = SyncData.diffHistory(local, first.historySeed, const {});
      expect(second.records, isEmpty);
    });

    test('内容变化才上传，且只对缺席的待删条目生成墓碑', () {
      final local = [_entry('a', 1000, seconds: 5)];
      final seed = {
        'a': SyncSnapshotItem(
            '{"id":"a","number":"A","title":"title-a","cover":"cover-a",'
            '"viewedAt":1000,"watchSeconds":0}',
            1000),
      };
      final diff = SyncData.diffHistory(local, seed, {'gone': 1234, 'a': 9});
      expect(diff.records, hasLength(2));
      final changed = diff.records.firstWhere((r) => r.key == 'a');
      expect(changed.del, isFalse);
      final tomb = diff.records.firstWhere((r) => r.key == 'gone');
      expect(tomb.del, isTrue);
      expect(tomb.t, 1234);
      expect(diff.pendingSent, {'gone'});
    });
  });

  group('mergeHistory', () {
    test('进度与观看时间取较大值，元数据取较新记录', () {
      final local = [
        HistoryEntry(
          id: 'a',
          number: 'A',
          title: 'old',
          cover: 'old-cover',
          viewedAt: 100,
          watchSeconds: 500,
        ),
      ];
      final remote = [
        SyncRecord(
          dataset: 'history',
          key: 'a',
          t: 200,
          value: _entry('a', 200, seconds: 10).toJson(),
        ),
      ];
      final merged = SyncData.mergeHistory(local, remote).single;
      expect(merged.watchSeconds, 500);
      expect(merged.viewedAt, 200);
      expect(merged.title, 'title-a');
    });

    test('墓碑删除本地条目', () {
      final merged = SyncData.mergeHistory(
        [_entry('a', 100)],
        [SyncRecord(dataset: 'history', key: 'a', t: 200, del: true)],
      );
      expect(merged, isEmpty);
    });
  });

  group('historySnapshot', () {
    test('合并远端记录并移除墓碑', () {
      final seed = {'a': SyncSnapshotItem('x', 1)};
      final records = [
        SyncRecord(dataset: 'history', key: 'a', t: 2, del: true),
        SyncRecord(
            dataset: 'history', key: 'b', t: 3, value: _entry('b', 3).toJson()),
      ];
      final snap = SyncData.historySnapshot(seed, records);
      expect(snap.containsKey('a'), isFalse);
      expect(snap['b']!.t, 3);
    });

    test('超出上限按时间淘汰', () {
      final seed = <String, SyncSnapshotItem>{};
      for (var i = 0; i < HistoryService.maxEntries + 5; i++) {
        seed['k$i'] = SyncSnapshotItem('v$i', i);
      }
      final snap = SyncData.historySnapshot(seed, const []);
      expect(snap, hasLength(HistoryService.maxEntries));
      expect(snap.containsKey('k0'), isFalse);
      expect(snap.containsKey('k${HistoryService.maxEntries + 4}'), isTrue);
    });
  });

  group('settings', () {
    test('diffSettings 忽略未变更的键，删除仅存在于快照的键', () {
      final current = <String, Object?>{'theme_mode': 'dark'};
      final snapshot = {
        'theme_mode': SyncSnapshotItem('"dark"', 1),
        'ui.hide_watched': SyncSnapshotItem('true', 1),
      };
      final diff = SyncData.diffSettings(current, snapshot, 500);
      expect(diff.records, hasLength(1));
      expect(diff.records.single.key, 'ui.hide_watched');
      expect(diff.records.single.del, isTrue);
    });

    test('writeRemoteSettings 只写入远端触及的键', () async {
      SharedPreferences.setMockInitialValues({
        'theme_mode': 'light',
        'subs.font_size': 18.0,
      });
      final prefs = await SharedPreferences.getInstance();
      await SyncData.writeRemoteSettings(prefs, [
        SyncRecord(dataset: 'settings', key: 'theme_mode', t: 1, value: 'dark'),
      ]);
      expect(prefs.getString('theme_mode'), 'dark');
      expect(prefs.getDouble('subs.font_size'), 18.0);
    });

    test('设备相关偏好不参与同步', () {
      final prefs = {
        'sync.auto_enabled': false,
        'theme_mode': 'dark',
      };
      final out = SyncData.applySettings(prefs, const []);
      expect(out.containsKey('theme_mode'), isTrue);
    });
  });

  group('HistoryService.clear', () {
    test('显式清空为每条历史写墓碑', () async {
      await HistoryService.replaceAll([_entry('a', 1), _entry('b', 2)]);
      await HistoryService.clear();
      final pending = await SyncData.loadPending();
      expect(pending.keys.toSet(), {'a', 'b'});
      expect(await HistoryService.list(), isEmpty);
    });
  });
}
