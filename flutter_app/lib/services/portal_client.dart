import 'dart:convert';

import 'package:http/http.dart' as http;

class PortalIdentity {
  final String uid;
  final String username;

  PortalIdentity({required this.uid, required this.username});
}

class PortalSession {
  final String base;
  final String cookie;
  final String uid;
  final String username;

  PortalSession({
    required this.base,
    required this.cookie,
    required this.uid,
    required this.username,
  });
}

/// Minimal client for the entry portal used by multi-device sync.
///
/// The portal cookie is kept in app-private storage and only sent to the
/// portal itself (never to vvsync).
class PortalClient {
  static final http.Client _http = http.Client();
  static const _timeout = Duration(seconds: 30);

  /// Accepts only an origin. Plain HTTP is allowed for loopback development,
  /// HTTPS everywhere else.
  static String normalizeBase(String raw) {
    final value = raw.trim();
    if (value.isEmpty) {
      throw const FormatException('请输入门户地址');
    }
    final uri = Uri.tryParse(value);
    if (uri == null || uri.host.isEmpty) {
      throw const FormatException('门户地址格式不正确');
    }
    if (uri.userInfo.isNotEmpty || uri.hasQuery || uri.hasFragment) {
      throw const FormatException('门户地址格式不正确');
    }
    if (uri.path.isNotEmpty && uri.path != '/') {
      throw const FormatException('门户地址只填域名，不要带路径');
    }
    final scheme = uri.scheme.toLowerCase();
    if (scheme == 'http') {
      final host = uri.host.toLowerCase();
      if (host != '127.0.0.1' && host != 'localhost' && host != '::1') {
        throw const FormatException('门户必须使用 HTTPS（本机测试除外）');
      }
    } else if (scheme != 'https') {
      throw const FormatException('门户必须使用 HTTPS');
    }
    final port = uri.hasPort ? uri.port : null;
    return Uri(scheme: scheme, host: uri.host, port: port).toString();
  }

  static Future<PortalSession> login(
      String base, String username, String password) async {
    final origin = normalizeBase(base);
    final response = await _http
        .post(
          Uri.parse('$origin/api/auth/login'),
          headers: {'Content-Type': 'application/json'},
          body: jsonEncode({'username': username, 'password': password}),
        )
        .timeout(_timeout);
    if (response.statusCode != 200) {
      throw PortalException(response.statusCode, _errorMessage(response));
    }
    final cookie = _sessionCookie(response);
    if (cookie.isEmpty) {
      throw PortalException(response.statusCode, '门户未返回登录 Cookie');
    }
    final identity = await me(origin, cookie);
    return PortalSession(
      base: origin,
      cookie: cookie,
      uid: identity.uid,
      username: identity.username,
    );
  }

  static Future<PortalIdentity> me(String base, String cookie) async {
    final origin = normalizeBase(base);
    final response = await _http.get(
      Uri.parse('$origin/api/me'),
      headers: {'Cookie': cookie, 'Accept': 'application/json'},
    ).timeout(_timeout);
    if (response.statusCode != 200) {
      throw PortalException(response.statusCode, _errorMessage(response));
    }
    final decoded = jsonDecode(response.body);
    if (decoded is! Map<String, dynamic>) {
      throw PortalException(response.statusCode, '门户返回格式错误');
    }
    final user = decoded['user'];
    if (user is! Map<String, dynamic>) {
      throw PortalException(response.statusCode, '门户返回格式错误');
    }
    final uid = (user['uid'] as String?)?.trim() ?? '';
    if (uid.isEmpty) {
      throw PortalException(response.statusCode, '门户未返回用户标识');
    }
    return PortalIdentity(
      uid: uid,
      username: (user['username'] as String?) ?? uid,
    );
  }

  /// Best-effort portal logout; local session state is cleared regardless.
  static Future<void> logout(String base, String cookie) async {
    try {
      final origin = normalizeBase(base);
      await _http.post(
        Uri.parse('$origin/api/auth/logout'),
        headers: {'Cookie': cookie},
      ).timeout(_timeout);
    } catch (_) {}
  }

  static String _errorMessage(http.Response response) {
    try {
      final decoded = jsonDecode(response.body);
      if (decoded is Map) {
        final msg = decoded['error'];
        if (msg is String && msg.trim().isNotEmpty) return msg;
      }
    } catch (_) {}
    return 'HTTP ${response.statusCode}';
  }

  static final _cookieRe =
      RegExp(r'(?:^|[,;]\s*)(__Host-entry_session|entry_session)=([^;,\s]+)');

  static String _sessionCookie(http.Response response) {
    final raw = response.headers['set-cookie'] ?? '';
    for (final match in _cookieRe.allMatches(raw)) {
      final name = match.group(1);
      final value = match.group(2);
      if (name != null && value != null && value.isNotEmpty) {
        return '$name=$value';
      }
    }
    return '';
  }
}

class PortalException implements Exception {
  final int statusCode;
  final String message;

  PortalException(this.statusCode, this.message);

  @override
  String toString() => message;
}
