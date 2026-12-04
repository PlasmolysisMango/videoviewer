/// Wire format shared with vvsync (`pkg/syncproto`) and the local backend.
library;

class SyncEnvelope {
  final String kid;
  final String eph;
  final String nonce;
  final String ct;

  SyncEnvelope({
    required this.kid,
    required this.eph,
    required this.nonce,
    required this.ct,
  });

  Map<String, dynamic> toJson() => {
        'kid': kid,
        'eph': eph,
        'nonce': nonce,
        'ct': ct,
      };

  static SyncEnvelope fromJson(Map<String, dynamic> j) => SyncEnvelope(
        kid: (j['kid'] as String?) ?? '',
        eph: (j['eph'] as String?) ?? '',
        nonce: (j['nonce'] as String?) ?? '',
        ct: (j['ct'] as String?) ?? '',
      );
}

class SyncRecord {
  final String dataset;
  final String key;
  final int t;
  final bool del;
  final Object? value;
  final SyncEnvelope? enc;
  final int rev;
  final String device;

  SyncRecord({
    required this.dataset,
    required this.key,
    required this.t,
    this.del = false,
    this.value,
    this.enc,
    this.rev = 0,
    this.device = '',
  });

  Map<String, dynamic> toJson() => {
        'd': dataset,
        'k': key,
        't': t,
        if (del) 'del': true,
        if (!del && value != null) 'v': value,
        if (enc != null) 'e': enc!.toJson(),
        if (rev > 0) 'r': rev,
        if (device.isNotEmpty) 'dev': device,
      };

  static SyncRecord fromJson(Map<String, dynamic> j) => SyncRecord(
        dataset: (j['d'] as String?) ?? '',
        key: (j['k'] as String?) ?? '',
        t: (j['t'] as num?)?.toInt() ?? 0,
        del: (j['del'] as bool?) ?? false,
        value: j['v'],
        enc: j['e'] is Map<String, dynamic>
            ? SyncEnvelope.fromJson(j['e'] as Map<String, dynamic>)
            : null,
        rev: (j['r'] as num?)?.toInt() ?? 0,
        device: (j['dev'] as String?) ?? '',
      );
}

class SyncRequest {
  final int protocol;
  final String deviceId;
  final int since;
  final bool first;
  final List<SyncRecord> changes;

  SyncRequest({
    this.protocol = 1,
    required this.deviceId,
    required this.since,
    required this.first,
    required this.changes,
  });

  Map<String, dynamic> toJson() => {
        'protocol': protocol,
        'device_id': deviceId,
        'since': since,
        'first': first,
        'changes': changes.map((r) => r.toJson()).toList(),
      };
}

class SyncResponse {
  final int protocol;
  final int revision;
  final int serverTime;
  final List<SyncRecord> records;
  final List<String> warnings;

  SyncResponse({
    required this.protocol,
    required this.revision,
    required this.serverTime,
    required this.records,
    required this.warnings,
  });

  static SyncResponse fromJson(Map<String, dynamic> j) => SyncResponse(
        protocol: (j['protocol'] as num?)?.toInt() ?? 0,
        revision: (j['revision'] as num?)?.toInt() ?? 0,
        serverTime: (j['server_time'] as num?)?.toInt() ?? 0,
        records: (j['records'] as List?)
                ?.whereType<Map<String, dynamic>>()
                .map(SyncRecord.fromJson)
                .toList() ??
            const [],
        warnings: (j['warnings'] as List?)?.cast<String>() ?? const [],
      );
}

class SyncRunResult {
  final String uid;
  final String username;
  final int revision;
  final List<SyncRecord> records;
  final bool authChanged;
  final bool telegramRestart;
  final List<String> warnings;

  SyncRunResult({
    required this.uid,
    required this.username,
    required this.revision,
    required this.records,
    required this.authChanged,
    required this.telegramRestart,
    required this.warnings,
  });

  static SyncRunResult fromJson(Map<String, dynamic> j) => SyncRunResult(
        uid: (j['uid'] as String?) ?? '',
        username: (j['username'] as String?) ?? '',
        revision: (j['revision'] as num?)?.toInt() ?? 0,
        records: (j['records'] as List?)
                ?.whereType<Map<String, dynamic>>()
                .map(SyncRecord.fromJson)
                .toList() ??
            const [],
        authChanged: (j['auth_changed'] as bool?) ?? false,
        telegramRestart: (j['telegram_restart'] as bool?) ?? false,
        warnings: (j['warnings'] as List?)?.cast<String>() ?? const [],
      );
}

class SyncStatus {
  final String boundUid;
  final String portalBase;
  final int revision;
  final int lastAt;
  final bool firstDone;

  SyncStatus({
    required this.boundUid,
    required this.portalBase,
    required this.revision,
    required this.lastAt,
    required this.firstDone,
  });

  static SyncStatus fromJson(Map<String, dynamic> j) => SyncStatus(
        boundUid: (j['bound_uid'] as String?) ?? '',
        portalBase: (j['portal_base'] as String?) ?? '',
        revision: (j['revision'] as num?)?.toInt() ?? 0,
        lastAt: (j['last_at'] as num?)?.toInt() ?? 0,
        firstDone: (j['first_done'] as bool?) ?? false,
      );
}

/// Error surface for the local sync endpoints, carrying the backend code.
class SyncApiException implements Exception {
  final int statusCode;
  final String code;
  final String message;

  SyncApiException(this.statusCode, this.code, this.message);

  @override
  String toString() => message.isEmpty ? code : message;
}