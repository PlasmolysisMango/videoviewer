import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:http/http.dart' as http;

import 'pid.dart';

/// BackendLauncher manages the Go HTTP server lifecycle.
///
/// On Android: Go server runs in the same process (via gomobile)
/// On Windows: Go server runs as a separate process
class BackendLauncher {
  BackendLauncher._();

  static const String _baseUrl = 'http://127.0.0.1:18888';
  static const MethodChannel _channel =
      MethodChannel('com.videoviewer/goserver');

  static Process? _windowsProcess;
  static bool _isInitialized = false;
  static String? _localToken;

  /// Returns the base URL for API calls.
  static String get baseUrl => _baseUrl;

  /// Capability token for native-only endpoints (auth/sync).
  static String? get localToken => _localToken;

  /// Returns whether the backend has been initialized.
  static bool get isInitialized => _isInitialized;

  /// Launches the Go backend server.
  ///
  /// This must be called before making any API requests.
  /// On Android, the server is started via platform channel (gomobile).
  /// On Windows, the server is started as a separate process.
  /// On Web, the backend must be running separately - this is a no-op.
  static Future<void> launch({
    String addr = '127.0.0.1:18888',
    String apiBase = '',
    String token = '',
    String cookie = '',
    String downloadDir = '',
  }) async {
    if (_isInitialized) {
      // 已初始化不代表后端还活着：Android 上进程可能被系统冻结/查杀后部分恢复，
      // 先做一次健康探测，失败则继续走重启流程。
      if (await _healthy()) {
        if (_localToken == null) await _loadLocalToken();
        debugPrint('BackendLauncher: already initialized (health check passed)');
        return;
      }
      debugPrint('BackendLauncher: marked initialized but backend is dead, restarting');
      _isInitialized = false;
    }

    // Web platform: backend must be running separately
    if (kIsWeb) {
      debugPrint('BackendLauncher: web platform detected, skipping backend launch');
      debugPrint('BackendLauncher: ensure Go server is running at $_baseUrl');
      _isInitialized = true;
      return;
    }

    if (Platform.isAndroid) {
      await _launchAndroid(
        addr: addr,
        apiBase: apiBase,
        token: token,
        cookie: cookie,
        downloadDir: downloadDir,
      );
    } else if (Platform.isWindows) {
      await _launchWindows(
        addr: addr,
        apiBase: apiBase,
        token: token,
        cookie: cookie,
        downloadDir: downloadDir,
      );
    } else {
      throw UnsupportedError(
          'Platform not supported: ${Platform.operatingSystem}');
    }

    // Wait for server to be ready
    await _waitForReady();
    await _loadLocalToken();
    _isInitialized = true;
    debugPrint('BackendLauncher: initialized successfully');
  }

  /// Loads the native capability token written by the embedded backend.
  static Future<void> _loadLocalToken() async {
    for (var attempt = 0; attempt < 15; attempt++) {
      try {
        var token = '';
        if (Platform.isAndroid) {
          token = await _channel.invokeMethod<String>('getLocalToken') ?? '';
        } else if (Platform.isWindows) {
          final home = Platform.environment['USERPROFILE'];
          if (home != null && home.isNotEmpty) {
            final file = File('$home\\.videoviewer\\local_api.token');
            if (await file.exists()) token = await file.readAsString();
          }
        }
        token = token.trim();
        if (token.isNotEmpty) {
          _localToken = token;
          return;
        }
      } catch (_) {}
      await Future.delayed(const Duration(milliseconds: 200));
    }
    debugPrint('BackendLauncher: local API token not available');
  }

  /// Stops the Go backend server.
  static Future<void> stop() async {
    if (!_isInitialized) {
      return;
    }

    // Web platform: no backend to stop
    if (kIsWeb) {
      _isInitialized = false;
      debugPrint('BackendLauncher: stopped (web)');
      return;
    }

    if (Platform.isAndroid) {
      await _stopAndroid();
    } else if (Platform.isWindows) {
      await _stopWindows();
    }

    _isInitialized = false;
    debugPrint('BackendLauncher: stopped');
  }

  // Android: Start via platform channel (gomobile)
  static Future<void> _launchAndroid({
    required String addr,
    required String apiBase,
    required String token,
    required String cookie,
    required String downloadDir,
  }) async {
    try {
      final result = await _channel.invokeMethod<String>('startServer', {
        'addr': addr,
        'apiBase': apiBase,
        'token': token,
        'cookie': cookie,
        'downloadDir': downloadDir,
      });

      if (result != null && result.isNotEmpty) {
        throw Exception('Failed to start Android server: $result');
      }
      debugPrint('BackendLauncher: Android server started via gomobile');
    } on PlatformException catch (e) {
      throw Exception('Platform error: ${e.message}');
    }
  }

  // Android: Stop via platform channel
  static Future<void> _stopAndroid() async {
    try {
      await _channel.invokeMethod('stopServer');
      debugPrint('BackendLauncher: Android server stopped');
    } on PlatformException catch (e) {
      debugPrint(
          'BackendLauncher: Error stopping Android server: ${e.message}');
    }
  }

  // Windows: Start as separate process
  static Future<void> _launchWindows({
    required String addr,
    required String apiBase,
    required String token,
    required String cookie,
    required String downloadDir,
  }) async {
    // Find the server executable
    final exePath = await _findWindowsExecutable();
    if (exePath == null) {
      throw Exception('Could not find javdbserver.exe');
    }

    final args = <String>['-addr', addr];
    if (apiBase.isNotEmpty) {
      args.addAll(['-api-base', apiBase]);
    }
    if (token.isNotEmpty) {
      args.addAll(['-token', token]);
    }
    if (cookie.isNotEmpty) {
      args.addAll(['-cookie', cookie]);
    }
    if (downloadDir.isNotEmpty) {
      args.addAll(['-dl-dir', downloadDir]);
    }
    // 父进程看门狗：主应用退出（含被强杀）后 server 自杀，避免残留进程。
    final parent = currentProcessId();
    if (parent > 0) {
      args.addAll(['-parent', '$parent']);
    }

    _windowsProcess = await Process.start(
      exePath,
      args,
      mode: ProcessStartMode.detached,
    );

    debugPrint(
        'BackendLauncher: Windows server started (PID: ${_windowsProcess!.pid})');
  }

  // Windows: Stop the process
  static Future<void> _stopWindows() async {
    if (_windowsProcess != null) {
      _windowsProcess!.kill();
      await _windowsProcess!.exitCode.timeout(
        const Duration(seconds: 5),
        onTimeout: () => -1,
      );
      _windowsProcess = null;
      debugPrint('BackendLauncher: Windows server stopped');
    }
  }

  // Find javdbserver.exe relative to the Flutter executable
  static Future<String?> _findWindowsExecutable() async {
    // Try relative to the executable directory
    final exeDir = File(Platform.resolvedExecutable).parent.path;
    final candidates = [
      '$exeDir\\javdbserver.exe',
      '$exeDir\\..\\javdbserver.exe',
      '$exeDir\\data\\javdbserver.exe',
    ];

    for (final path in candidates) {
      if (await File(path).exists()) {
        return path;
      }
    }

    // Try current directory
    if (await File('javdbserver.exe').exists()) {
      return 'javdbserver.exe';
    }

    return null;
  }

  // Wait for the server to become ready
  static Future<void> _waitForReady({int timeoutMs = 10000}) async {
    final stopwatch = Stopwatch()..start();
    final client = http.Client();

    while (stopwatch.elapsedMilliseconds < timeoutMs) {
      try {
        final response = await client.get(
          Uri.parse('$_baseUrl/health'),
          headers: {'Accept': 'application/json'},
        ).timeout(const Duration(milliseconds: 1000));

        if (response.statusCode == 200) {
          final data = jsonDecode(response.body) as Map<String, dynamic>;
          if (data['status'] == 'ok') {
            debugPrint(
              'BackendLauncher: server ready in ${stopwatch.elapsedMilliseconds}ms',
            );
            return;
          }
        }
      } catch (_) {
        // Server not ready yet, continue waiting
      }

      await Future.delayed(const Duration(milliseconds: 200));
    }

    throw TimeoutException(
      'Server startup timeout after ${timeoutMs}ms',
      Duration(milliseconds: timeoutMs),
    );
  }

  /// Lightweight liveness probe against the embedded backend.
  static Future<bool> _healthy() async {
    try {
      final response = await http
          .get(Uri.parse('$_baseUrl/health'))
          .timeout(const Duration(milliseconds: 1500));
      return response.statusCode == 200;
    } catch (_) {
      return false;
    }
  }

  /// Ensures the embedded backend is reachable, restarting it if needed.
  ///
  /// Called by the healing HTTP client when a request dies with a connection
  /// error (the backend process may have been reclaimed by the OS while the
  /// app was in the background). Web has no embedded backend to heal.
  static Future<void> ensureRunning() async {
    if (kIsWeb) {
      return;
    }
    if (await _healthy()) {
      return;
    }
    debugPrint('BackendLauncher: backend unreachable, restarting...');
    _isInitialized = false;
    await launch();
  }
}

/// Creates an HTTP client that transparently recovers the embedded backend
/// and retries once when a request fails at the connection level.
http.Client createHealingClient() => _HealingClient();

class _HealingClient extends http.BaseClient {
  final http.Client _inner = http.Client();
  bool _healing = false;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    try {
      return await _inner.send(request);
    } catch (e) {
      // Only connection-level failures (refused/reset/closed) indicate the
      // local backend is gone; HTTP error responses are returned as-is.
      if (kIsWeb || _healing || !_isConnectionError(e)) {
        rethrow;
      }
      debugPrint('HealingClient: local backend unreachable ($e), recovering...');
      _healing = true;
      try {
        await BackendLauncher.ensureRunning();
        return await _inner.send(request);
      } finally {
        _healing = false;
      }
    }
  }

  static bool _isConnectionError(Object e) {
    return e is SocketException || e is http.ClientException;
  }
}
