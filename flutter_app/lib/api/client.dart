import 'dart:convert';
import 'package:http/http.dart' as http;

import '../services/backend_launcher.dart';
import 'aacg_models.dart';
import 'asmr_models.dart';
import 'models.dart';
import 'sync_models.dart';
import 'telegram_models.dart';

class JavDBClient {
  final String baseUrl;
  String? _token;
  String? _localToken;

  // 自愈 HTTP client：本机内嵌后端被系统冻结/回收导致连接级失败时，
  // 先拉起后端再重试一次（仅非 Web 平台生效）。
  final http.Client _http = createHealingClient();

  JavDBClient(this.baseUrl);

  String? get token => _token;

  void setToken(String? token) {
    _token = token;
  }

  /// Capability token for the native-only sync/auth endpoints.
  void setLocalToken(String? token) {
    _localToken = token;
  }

  Map<String, String> get _headers => {
        'Content-Type': 'application/json',
        if (_token != null) 'Authorization': 'Bearer $_token',
        if (_localToken != null && _localToken!.isNotEmpty)
          'X-VV-Local-Token': _localToken!,
      };

  /// Backend-reported JavDB login state (survives sync-applied credentials).
  Future<Map<String, dynamic>> authStatus() async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/auth/status'),
      headers: _headers,
    );
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _apiError(response, 'auth status failed');
  }

  Future<Map<String, dynamic>> syncStatus() async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/sync/status'),
      headers: _headers,
    );
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _syncError(response);
  }

  Future<Map<String, dynamic>> syncRun({
    required String portalBase,
    required String portalCookie,
    required String deviceId,
    bool first = false,
    bool skipCredentials = false,
    List<SyncRecord> changes = const [],
  }) async {
    final response = await _http
        .post(
          Uri.parse('$baseUrl/api/sync/run'),
          headers: _headers,
          body: jsonEncode({
            'portal_base': portalBase,
            'portal_cookie': portalCookie,
            'device_id': deviceId,
            'first': first,
            'skip_credentials': skipCredentials,
            'changes': changes.map((r) => r.toJson()).toList(),
          }),
        )
        .timeout(const Duration(seconds: 90));
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _syncError(response);
  }

  Future<Map<String, dynamic>> syncRebind({
    required String portalBase,
    required String portalCookie,
    required String deviceId,
    String confirm = 'WIPE',
  }) async {
    final response = await _http
        .post(
          Uri.parse('$baseUrl/api/sync/rebind'),
          headers: _headers,
          body: jsonEncode({
            'portal_base': portalBase,
            'portal_cookie': portalCookie,
            'device_id': deviceId,
            'confirm': confirm,
          }),
        )
        .timeout(const Duration(seconds: 60));
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _syncError(response);
  }

  SyncApiException _syncError(http.Response response) {
    var code = 'sync_failed';
    var message = '';
    try {
      final decoded = jsonDecode(response.body);
      if (decoded is Map) {
        final rawCode = decoded['error'];
        if (rawCode is String && rawCode.isNotEmpty) code = rawCode;
        final rawMessage = decoded['message'];
        if (rawMessage is String) message = rawMessage;
      }
    } catch (_) {}
    if (message.isEmpty) message = code;
    return SyncApiException(response.statusCode, code, message);
  }

  Future<Map<String, dynamic>> login(String username, String password) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/login'),
      headers: {'Content-Type': 'application/json'},
      body: jsonEncode({'username': username, 'password': password}),
    );

    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      _token = data['token'];
      return data;
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Login failed');
    }
  }

  /// 影片/演员搜索：scope 传 'movie'（默认）或 'actor'。
  /// sort 可选：relevance / newest / oldest / highest / lowest / most_magnets。
  Future<Map<String, dynamic>> search(String query,
      {int page = 1,
      int limit = 20,
      String scope = 'movie',
      String? sort}) async {
    final params = <String, String>{
      'q': query,
      'page': page.toString(),
      'limit': limit.toString(),
      'scope': scope,
    };
    if (sort != null && sort.isNotEmpty) {
      params['sort'] = sort;
    }
    final uri =
        Uri.parse('$baseUrl/api/search').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Search failed');
    }
  }

  /// 获取影片详情。cast=true 仅拉详情（跳过磁链查询），
  /// 供搜索结果渐进补演员使用，速度快得多。withMagnets=false 时磁链
  /// 由详情页按需（展开磁链区）通过 getMagnets 单独加载。
  Future<Map<String, dynamic>> getMovie(String id,
      {bool cast = false, bool withMagnets = true}) async {
    final params = <String, String>{
      if (cast) 'cast': '1',
      if (!withMagnets) 'magnets': '0',
    };
    final uri = Uri.parse('$baseUrl/api/movie/$id')
        .replace(queryParameters: params.isEmpty ? null : params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get movie failed');
    }
  }

  /// 相似推荐：/api/similar/{id}。后端按同女演员 / 同系列 / 同题材
  /// 三维度并行聚合打分；未导入网页版 Cookie 时题材维度静默跳过。
  /// 返回 {"similar": [{"movie": {...}, "reason": "..."}]}。
  Future<Map<String, dynamic>> getSimilarMovies(String movieId) async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/similar/$movieId'),
      headers: _headers,
    );

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get similar movies failed');
    }
  }

  /// JavDB 用户评论：/api/reviews/{id}?page=&sort=hotly|latest。
  /// 走 app API（公开可用），返回 {"reviews": [...], "current_page": n, "total": n}。
  Future<Map<String, dynamic>> getReviews(String movieId,
      {int page = 1, String sort = 'hotly'}) async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/reviews/$movieId?page=$page&sort=$sort'),
      headers: _headers,
    );

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get reviews failed');
    }
  }

  Future<Map<String, dynamic>> getRanking(String kind,
      {String? category,
      String? period,
      String? year,
      String? vtype,
      int page = 1,
      int limit = 20}) async {
    final params = <String, String>{
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (category != null && category.isNotEmpty) {
      params['category'] = category;
    }
    if (period != null && period.isNotEmpty) {
      params['period'] = period;
    }
    if (year != null && year.isNotEmpty) {
      params['year'] = year;
    }
    if (vtype != null && vtype.isNotEmpty) {
      params['vtype'] = vtype;
    }

    final uri = Uri.parse('$baseUrl/api/ranking/$kind')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get ranking failed');
    }
  }

  /// 搜索 JavDB 社区影单（合集）：/api/lists/search?q=
  Future<List<Map<String, dynamic>>> searchLists(String query,
      {int page = 1}) async {
    final uri =
        Uri.parse('$baseUrl/api/lists/search').replace(queryParameters: {
      'q': query,
      'page': page.toString(),
    });
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return (data['lists'] as List?)
              ?.map((e) => e as Map<String, dynamic>)
              .toList() ??
          const <Map<String, dynamic>>[];
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Search lists failed');
    }
  }

  /// 获取一个影单的影片列表：/api/lists/{id}
  /// sort 可选：newest / oldest / highest / most_magnets 等（客户端排序）。
  Future<Map<String, dynamic>> getListMovies(String listId,
      {int page = 1, int limit = 20, String? sort}) async {
    final params = <String, String>{
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (sort != null && sort.isNotEmpty) {
      params['sort'] = sort;
    }
    final uri = Uri.parse('$baseUrl/api/lists/$listId')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get list movies failed');
    }
  }

  /// 获取已订阅条目（合集/题材/演员混合，按 kind 字段区分）：/api/subscriptions
  Future<List<Map<String, dynamic>>> getSubscriptions() async {
    final response = await _http.get(Uri.parse('$baseUrl/api/subscriptions'),
        headers: _headers);

    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return (data['subscriptions'] as List?)
              ?.map((e) => e as Map<String, dynamic>)
              .toList() ??
          const <Map<String, dynamic>>[];
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get subscriptions failed');
    }
  }

  /// 新增订阅：kind 为 collection / genre / actor；重复订阅时刷新元数据。
  Future<void> subscribe(String kind, String id, String name,
      {int moviesCount = 0, String? avatar, String? group}) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/subscriptions'),
      headers: _headers,
      body: jsonEncode({
        'id': id,
        'name': name,
        'kind': kind,
        if (moviesCount > 0) 'movies_count': moviesCount,
        if (avatar != null && avatar.isNotEmpty) 'avatar': avatar,
        if (group != null && group.isNotEmpty) 'group': group,
      }),
    );
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Subscribe failed');
    }
  }

  /// 取消订阅：DELETE /api/subscriptions/{id}?kind=
  Future<void> unsubscribe(String kind, String id) async {
    final uri = Uri.parse('$baseUrl/api/subscriptions/$id')
        .replace(queryParameters: {'kind': kind});
    final response = await _http.delete(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Unsubscribe failed');
    }
  }

  // ---------------------------------------------------------------------------
  // 用户态（标记/清单）：与 JavDB 登录账号双向同步
  // ---------------------------------------------------------------------------

  /// 401 时抛出含 "login required" 的异常，供上层触发静默重登。
  Exception _authOrServer(http.Response response, String fallback) {
    String msg = fallback;
    try {
      msg = (jsonDecode(response.body)['error'] as String?) ?? fallback;
    } catch (_) {}
    if (response.statusCode == 401) {
      return Exception('login required: $msg');
    }
    return Exception(msg);
  }

  /// 我的想看/看过影片（与 JavDB 账号同步）。
  /// status: want_watch | watched
  Future<List<Map<String, dynamic>>> getUserMarks(String status,
      {int page = 1}) async {
    final uri = Uri.parse('$baseUrl/api/user/marks')
        .replace(queryParameters: {'status': status, 'page': page.toString()});
    final response = await _http.get(uri, headers: _headers);
    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return (data['movies'] as List?)
              ?.map((e) => e as Map<String, dynamic>)
              .toList() ??
          const <Map<String, dynamic>>[];
    }
    throw _authOrServer(response, 'Get marks failed');
  }

  /// 标记影片为想看/看过（与 JavDB 账号同步）。
  Future<Map<String, dynamic>> setUserMark(
      String movieId, String status) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/user/marks'),
      headers: _headers,
      body: jsonEncode({'movie_id': movieId, 'status': status}),
    );
    if (response.statusCode == 200) {
      return jsonDecode(response.body)['mark'] as Map<String, dynamic>? ?? {};
    }
    throw _authOrServer(response, 'Set mark failed');
  }

  /// 取消标记（幂等）。
  Future<void> clearUserMark(String movieId) async {
    final response = await _http.delete(
      Uri.parse('$baseUrl/api/user/marks')
          .replace(queryParameters: {'movie_id': movieId}),
      headers: _headers,
    );
    if (response.statusCode != 200) {
      throw _authOrServer(response, 'Clear mark failed');
    }
  }

  /// 我的清单。传 [movieId] 时返回带 has_movie 标志的 simple 变体。
  Future<List<Map<String, dynamic>>> getUserLists({String? movieId}) async {
    final uri = Uri.parse('$baseUrl/api/user/lists').replace(queryParameters: {
      if (movieId != null && movieId.isNotEmpty) 'movie_id': movieId,
    });
    final response = await _http.get(uri, headers: _headers);
    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return (data['lists'] as List?)
              ?.map((e) => e as Map<String, dynamic>)
              .toList() ??
          const <Map<String, dynamic>>[];
    }
    throw _authOrServer(response, 'Get lists failed');
  }

  /// 新建清单，返回含 id 的清单对象。
  Future<Map<String, dynamic>> createUserList(String name) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/user/lists'),
      headers: _headers,
      body: jsonEncode({'name': name}),
    );
    if (response.statusCode == 200) {
      return jsonDecode(response.body)['list'] as Map<String, dynamic>? ?? {};
    }
    throw _authOrServer(response, 'Create list failed');
  }

  /// 删除清单。
  Future<void> deleteUserList(String id) async {
    final response = await _http.delete(
      Uri.parse('$baseUrl/api/user/lists/$id'),
      headers: _headers,
    );
    if (response.statusCode != 200) {
      throw _authOrServer(response, 'Delete list failed');
    }
  }

  /// 清单改名。
  Future<void> renameUserList(String id, String name) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/user/lists/$id/rename'),
      headers: _headers,
      body: jsonEncode({'name': name}),
    );
    if (response.statusCode != 200) {
      throw _authOrServer(response, 'Rename list failed');
    }
  }

  /// 从清单移除影片（移动端 API 仅提供移除方向）。
  Future<void> removeMovieFromList(
      String listId, String listName, String movieId) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/user/lists/$listId/remove-movie'),
      headers: _headers,
      body: jsonEncode({'movie_id': movieId, 'list_name': listName}),
    );
    if (response.statusCode != 200) {
      throw _authOrServer(response, 'Remove from list failed');
    }
  }

  /// 退出登录（清除后端会话与本地凭据）。
  Future<void> logout() async {
    try {
      await _http.post(Uri.parse('$baseUrl/api/logout'), headers: _headers);
    } catch (_) {
      // 本地清理不受影响，忽略网络错误。
    }
  }

  Future<Map<String, dynamic>> getMagnets(String movieId) async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/magnets/$movieId'),
      headers: _headers,
    );

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get magnets failed');
    }
  }

  Future<Map<String, dynamic>> getTags({String? category}) async {
    final params = <String, String>{};
    if (category != null && category.isNotEmpty) {
      params['category'] = category;
    }

    final uri = Uri.parse('$baseUrl/api/tags').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get tags failed');
    }
  }

  /// 题材（tag）影片浏览：/api/genre?group={web_group_id}&tag={tag_id}。
  /// 走 JavDB app 端 /v1/movies/tags（仅需 app 登录，无需网页版 Cookie），
  /// group 仅作兼容参数，app 端 tag id 全局唯一。
  Future<Map<String, dynamic>> getGenreMovies(String group, String tag,
      {int page = 1, int limit = 20, String? sort}) async {
    final params = <String, String>{
      'group': group,
      'tag': tag,
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (sort != null && sort.isNotEmpty) {
      params['sort'] = sort;
    }
    final uri =
        Uri.parse('$baseUrl/api/genre').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get genre movies failed');
    }
  }

  /// 把详情页类型标签解析成题材页坐标（group+tag）：详情标签有 app 端
  /// 全局唯一 tag id，分组号由题材库补齐。题材库找不到时返回 null
  /// （调用方降级关键词搜索），其余错误上抛由调用方兜底。
  Future<Map<String, dynamic>?> resolveTag(String name, {String? id}) async {
    final params = <String, String>{'name': name};
    if (id != null && id.isNotEmpty) params['id'] = id;
    final uri =
        Uri.parse('$baseUrl/api/tags/resolve').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    if (response.statusCode == 404) return null;
    final error = jsonDecode(response.body);
    throw Exception(error['error'] ?? 'Resolve tag failed');
  }

  /// 导入网页版登录 Cookie（解锁题材浏览等登录墙页面）。
  Future<void> setWebCookie(String cookie) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/web-cookie'),
      headers: _headers,
      body: jsonEncode({'cookie': cookie}),
    );
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Set web cookie failed');
    }
  }

  Future<Map<String, dynamic>> getActor(String id) async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/actor/$id'),
      headers: _headers,
    );

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get actor failed');
    }
  }

  /// 演员的作品列表（演员专题页），支持分页和排序。
  /// sort 可选：newest / oldest / highest / most_magnets。
  Future<Map<String, dynamic>> actorMovies(String actorId,
      {int page = 1, int limit = 20, String? sort, String? mode}) async {
    final params = <String, String>{
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (sort != null && sort.isNotEmpty) {
      params['sort'] = sort;
    }
    // mode: 空=全部 / 'solo'=单体作品（服务端过滤）/ 'costar'=共演作品（后端差集）
    if (mode != null && mode.isNotEmpty) {
      params['mode'] = mode;
    }
    final uri = Uri.parse('$baseUrl/api/actor-movies/$actorId')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Get actor movies failed');
    }
  }

  // AV endpoints (MissAV/Jable/HohoJ)

  static List<String>? _cachedSources; // 片源清单是静态数据，进程内缓存避免每次进详情页重复请求

  Future<List<String>> avSources() async {
    final cached = _cachedSources;
    if (cached != null) return cached;
    final uri = Uri.parse('$baseUrl/api/av/sources');
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      final sources = (data['sources'] as List).cast<String>();
      _cachedSources = sources;
      return sources;
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Failed to get AV sources');
    }
  }

  Future<Map<String, dynamic>> avSearch(String query,
      {int page = 1, int limit = 20, String? source}) async {
    final params = <String, String>{
      'q': query,
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }

    final uri =
        Uri.parse('$baseUrl/api/av/search').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV search failed');
    }
  }

  /// LTX 专区：聚合各支持站的 LTX 片源（JavGG）。
  /// 返回 {"videos": [...], "page": N, "sources": [...]}。
  Future<Map<String, dynamic>> avLTX(
      {int page = 1, int limit = 20, String? source}) async {
    final params = <String, String>{
      'page': page.toString(),
      'limit': limit.toString(),
    };
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }

    final uri =
        Uri.parse('$baseUrl/api/av/ltx').replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV LTX failed');
    }
  }

  Future<Map<String, dynamic>> avDetail(String code, {String? source}) async {
    final params = <String, String>{};
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }

    final uri = Uri.parse('$baseUrl/api/av/detail/$code')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV detail failed');
    }
  }

  Future<Map<String, dynamic>> avResolve(String code,
      {String? source, String? variant}) async {
    final params = <String, String>{};
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }
    if (variant != null && variant.isNotEmpty) {
      params['variant'] = variant;
    }

    final uri = Uri.parse('$baseUrl/api/av/resolve/$code')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV resolve failed');
    }
  }

  /// 轻量探测番号可用变体（仅抓取 HTML，不拉取播放列表）。
  /// 用于详情页快速展示变体按钮，用户点击后才按需调用 avResolve。
  Future<Map<String, dynamic>> avProbe(String code, {String? source}) async {
    final params = <String, String>{};
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }

    final uri = Uri.parse('$baseUrl/api/av/probe/$code')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV probe failed');
    }
  }

  /// 注入 Cloudflare cf_clearance Cookie，后续请求自动携带。
  Future<void> avSetCFCookie(String host, String cookie, {String? ua}) async {
    final uri = Uri.parse('$baseUrl/api/av/cf-cookie');
    final response = await _http.post(uri,
        headers: _headers,
        body: jsonEncode({
          'host': host,
          'cookie': cookie,
          if (ua != null) 'ua': ua,
        }));

    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'CF cookie injection failed');
    }
  }

  Future<Map<String, dynamic>> avPlay(String code, {String? source}) async {
    final params = <String, String>{};
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }

    final uri = Uri.parse('$baseUrl/api/av/play/$code')
        .replace(queryParameters: params);
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV play failed');
    }
  }

  Future<Map<String, dynamic>> avDownload(String code,
      {String? source, String? downloadDir}) async {
    final params = <String, String>{};
    if (source != null && source.isNotEmpty) {
      params['source'] = source;
    }
    if (downloadDir != null && downloadDir.isNotEmpty) {
      params['download_dir'] = downloadDir;
    }

    final uri = Uri.parse('$baseUrl/api/av/download/$code')
        .replace(queryParameters: params);
    final response = await _http.post(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'AV download failed');
    }
  }

  // ---- 下载队列（异步任务，后端 /api/downloads） ----

  /// 列出全部下载任务（最新在前）。
  Future<List<DownloadTask>> listDownloads() async {
    final uri = Uri.parse('$baseUrl/api/downloads');
    final response = await _http.get(uri, headers: _headers);
    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return (data['tasks'] as List)
          .map((t) => DownloadTask.fromJson(t as Map<String, dynamic>))
          .toList();
    }
    final error = jsonDecode(response.body);
    throw Exception(error['error'] ?? 'List downloads failed');
  }

  /// 创建下载任务（加入队列）；dir 空则由后端用默认下载目录。
  Future<DownloadTask> createDownload({
    required String code,
    String title = '',
    String cover = '',
    String source = '',
    String variant = '',
    int qualityHeight = 0,
    String dir = '',
  }) async {
    final uri = Uri.parse('$baseUrl/api/downloads');
    final response = await _http.post(uri,
        headers: _headers,
        body: jsonEncode({
          'code': code,
          'title': title,
          'cover': cover,
          'source': source,
          'variant': variant,
          'quality_height': qualityHeight,
          'dir': dir,
        }));
    if (response.statusCode == 200) {
      final data = jsonDecode(response.body);
      return DownloadTask.fromJson(data['task'] as Map<String, dynamic>);
    }
    final error = jsonDecode(response.body);
    throw Exception(error['error'] ?? 'Create download failed');
  }

  /// 取消任务（排队中/下载中）。
  Future<void> cancelDownload(String id) async {
    final uri = Uri.parse('$baseUrl/api/downloads/$id/cancel');
    final response = await _http.post(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Cancel download failed');
    }
  }

  /// 暂停任务（排队中/下载中）：中断下载并保留断点，可继续续传。
  Future<void> pauseDownload(String id) async {
    final uri = Uri.parse('$baseUrl/api/downloads/$id/pause');
    final response = await _http.post(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Pause download failed');
    }
  }

  /// 继续已暂停的任务（从断点续传，不重置进度）。
  Future<void> resumeDownload(String id) async {
    final uri = Uri.parse('$baseUrl/api/downloads/$id/resume');
    final response = await _http.post(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Resume download failed');
    }
  }

  /// 重试失败/已取消的任务。
  Future<void> retryDownload(String id) async {
    final uri = Uri.parse('$baseUrl/api/downloads/$id/retry');
    final response = await _http.post(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Retry download failed');
    }
  }

  /// 删除任务记录（deleteFile 为 true 时同时删除已下载文件）。
  Future<void> deleteDownload(String id, {bool deleteFile = false}) async {
    final uri = Uri.parse('$baseUrl/api/downloads/$id')
        .replace(queryParameters: {'delete_file': deleteFile ? '1' : '0'});
    final response = await _http.delete(uri, headers: _headers);
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Delete download failed');
    }
  }

  /// 同步下载队列配置（并发上限 / 限速，speedLimitMbps=0 表示不限速）。
  Future<void> setDownloadConfig({
    required int maxConcurrent,
    required int speedLimitMbps,
  }) async {
    final uri = Uri.parse('$baseUrl/api/downloads/config');
    final response = await _http.post(uri,
        headers: _headers,
        body: jsonEncode({
          'max_concurrent': maxConcurrent,
          'speed_limit_mbps': speedLimitMbps,
        }));
    if (response.statusCode != 200) {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Set download config failed');
    }
  }

  /// 字幕：搜索某番号在 subtitlecat / avsubtitles 上的可用条目列表。
  Future<Map<String, dynamic>> searchSubtitles(String code) async {
    final uri = Uri.parse('$baseUrl/api/subtitles/search')
        .replace(queryParameters: {'code': code});
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return jsonDecode(response.body);
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Subtitle search failed');
    }
  }

  /// 字幕：自动挑选最佳语言（中文优先）并返回 SRT 文本。
  /// 来源信息在响应头（package:http 已归一为小写键）。
  Future<Map<String, String?>> autoSubtitle(String code) async {
    final uri = Uri.parse('$baseUrl/api/subtitles/auto')
        .replace(queryParameters: {'code': code});
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return {
        'srt': response.body,
        'source': response.headers['x-sub-source'],
        'lang': response.headers['x-sub-lang'],
        'name': response.headers['x-sub-name'],
      };
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Subtitle load failed');
    }
  }

  /// 字幕：下载指定条目，返回 SRT 文本与来源头。
  Future<Map<String, String?>> downloadSubtitle({
    required String code,
    required String source,
    required String ref,
    String? lang,
  }) async {
    final uri = Uri.parse('$baseUrl/api/subtitles/download').replace(
      queryParameters: {
        'code': code,
        'source': source,
        'ref': ref,
        if (lang != null && lang.isNotEmpty) 'lang': lang,
      },
    );
    final response = await _http.get(uri, headers: _headers);

    if (response.statusCode == 200) {
      return {
        'srt': response.body,
        'source': response.headers['x-sub-source'],
        'lang': response.headers['x-sub-lang'],
        'name': response.headers['x-sub-name'],
      };
    } else {
      final error = jsonDecode(response.body);
      throw Exception(error['error'] ?? 'Subtitle download failed');
    }
  }

  // ---- 字幕自动校准（后端 /api/subtitles/sync/*） ----

  Map<String, dynamic> _decodeMap(http.Response response) {
    try {
      final decoded = jsonDecode(response.body);
      if (decoded is Map<String, dynamic>) return decoded;
    } catch (_) {}
    return const {};
  }

  Exception _apiError(http.Response response, String fallback) {
    final msg = (_decodeMap(response)['error'] as String?)?.trim();
    return Exception(msg != null && msg.isNotEmpty
        ? msg
        : '$fallback (HTTP ${response.statusCode})');
  }

  Future<Map<String, dynamic>> getSubsyncConfig() async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/subtitles/sync/config'),
      headers: _headers,
    );
    if (response.statusCode != 200) {
      throw _apiError(response, '字幕校准配置读取失败');
    }
    return _decodeMap(response);
  }

  /// 推送配置（任意子集）；返回后端合并后的完整配置。
  Future<Map<String, dynamic>> setSubsyncConfig(
      Map<String, dynamic> patch) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/subtitles/sync/config'),
      headers: _headers,
      body: jsonEncode(patch),
    );
    if (response.statusCode != 200) {
      throw _apiError(response, '字幕校准配置保存失败');
    }
    return _decodeMap(response);
  }

  /// 提交按需同步；命中缓存直接带 result，否则返回 job_id。
  Future<Map<String, dynamic>> createSubsyncJob({
    required String code,
    required String playbackSource,
    required String subtitleSource,
    required String subtitleName,
    required String lang,
    required List<Map<String, dynamic>> cues,
  }) async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/subtitles/sync'),
      headers: _headers,
      body: jsonEncode({
        'code': code,
        'playback_source': playbackSource,
        'subtitle': {
          'source': subtitleSource,
          'name': subtitleName,
          'lang': lang,
          'cues': cues,
        },
      }),
    );
    if (response.statusCode != 200 && response.statusCode != 202) {
      throw _apiError(response, '字幕同步提交失败');
    }
    return _decodeMap(response);
  }

  Future<Map<String, dynamic>> getSubsyncJob(String id) async {
    final response = await _http.get(
      Uri.parse('$baseUrl/api/subtitles/sync/jobs/$id'),
      headers: _headers,
    );
    if (response.statusCode != 200) {
      throw _apiError(response, '字幕同步进度读取失败');
    }
    return _decodeMap(response);
  }

  Future<Map<String, dynamic>> runPrewarm() async {
    final response = await _http.post(
      Uri.parse('$baseUrl/api/subtitles/prewarm/run'),
      headers: _headers,
      body: jsonEncode(const <String, dynamic>{}),
    );
    if (response.statusCode != 200 && response.statusCode != 202) {
      throw _apiError(response, '预热启动失败');
    }
    return _decodeMap(response);
  }

  // ---- AACG 专栏（镜像站，后端 /api/aacg/*） ----

  /// GET 并解析 JSON；非 200 统一抛出后端 error 文案。
  Future<Map<String, dynamic>> _getJson(Uri uri) async {
    final response = await _http.get(uri, headers: _headers);
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    final error = jsonDecode(response.body);
    throw Exception(error['error'] ?? 'Request failed');
  }

  /// 推荐流（首页 feed）第 page 页；镜像由后端自动发现并缓存。
  Future<AacgFeedPage> aacgHome({int page = 1}) async {
    final uri = Uri.parse('$baseUrl/api/aacg/home')
        .replace(queryParameters: {'page': page.toString()});
    return AacgFeedPage.fromJson(await _getJson(uri));
  }

  /// 站点分类导航列表。
  Future<List<AacgCategory>> aacgCategories() async {
    final data = await _getJson(Uri.parse('$baseUrl/api/aacg/categories'));
    return (data['categories'] as List<dynamic>?)
            ?.map((e) => AacgCategory.fromJson(e as Map<String, dynamic>))
            .toList() ??
        const <AacgCategory>[];
  }

  /// 分类流第 page 页；url 来自 aacgCategories 的分类条目。
  Future<AacgFeedPage> aacgFeed(String url, {int page = 1}) async {
    final uri = Uri.parse('$baseUrl/api/aacg/feed')
        .replace(queryParameters: {'url': url, 'page': page.toString()});
    return AacgFeedPage.fromJson(await _getJson(uri));
  }

  /// 站内搜索第 page 页。
  Future<AacgFeedPage> aacgSearch(String query, {int page = 1}) async {
    final uri = Uri.parse('$baseUrl/api/aacg/search')
        .replace(queryParameters: {'q': query, 'page': page.toString()});
    return AacgFeedPage.fromJson(await _getJson(uri));
  }

  /// 文章详情（正文 + 视频链接）。
  Future<AacgArticleDetail> aacgArticle(String url) async {
    final uri = Uri.parse('$baseUrl/api/aacg/article')
        .replace(queryParameters: {'url': url});
    return AacgArticleDetail.fromJson(await _getJson(uri));
  }

  /// 播放前动态选源：候选列表一次性交给后端并行做两阶段验活（播放列表 +
  /// key/首分片深度验证），返回播放列表级可用地址（深度通过者在前，首项即
  /// 默认播放源，其余可作备用源）与深度验证通过的 playable 子集；全部不可用
  /// 时均为空列表。多个 url 参数按 Iterable 输出重复键。旧后端无 playable
  /// 字段时按播放列表级结果退化（playable = urls），只有单个 url 字段的
  /// 更旧后端退化为单候选。
  Future<AacgProbeResult> aacgProbe(List<String> urls) async {
    final uri = Uri.parse('$baseUrl/api/aacg/probe')
        .replace(queryParameters: {'url': urls});
    final data = await _getJson(uri);
    final list = (data['urls'] as List<dynamic>?)?.cast<String>();
    final usable =
        list?.where((u) => u.isNotEmpty).toList() ?? const <String>[];
    if (data.containsKey('playable')) {
      final playable = (data['playable'] as List<dynamic>?)
              ?.cast<String>()
              .where((u) => u.isNotEmpty)
              .toList() ??
          const <String>[];
      return AacgProbeResult(urls: usable, playable: playable);
    }
    if (list != null) {
      return AacgProbeResult(urls: usable, playable: usable);
    }
    final single = data['url'] as String? ?? '';
    final legacy = single.isEmpty ? const <String>[] : <String>[single];
    return AacgProbeResult(urls: legacy, playable: legacy);
  }

  // ---- ASMR 专区（asmr1.cc，后端 /api/asmr/*） ----

  /// 首屏：分类 + 高频标签（标签即创作者/演员）。
  Future<AsmrHome> asmrHome() async {
    return AsmrHome.fromJson(
        await _getJson(Uri.parse('$baseUrl/api/asmr/home')));
  }

  /// 标签分页（按作品数降序）；query 非空时按名称搜索。
  Future<AsmrTagPage> asmrTags({String query = '', int page = 1}) async {
    final uri = Uri.parse('$baseUrl/api/asmr/tags').replace(queryParameters: {
      'page': page.toString(),
      if (query.isNotEmpty) 'q': query,
    });
    return AsmrTagPage.fromJson(await _getJson(uri));
  }

  /// 文章流第 page 页，可按分类/标签/关键词筛选。
  Future<AsmrFeedPage> asmrFeed({
    int page = 1,
    int? category,
    int? tag,
    String query = '',
  }) async {
    final uri = Uri.parse('$baseUrl/api/asmr/feed').replace(queryParameters: {
      'page': page.toString(),
      if (category != null) 'category': category.toString(),
      if (tag != null) 'tag': tag.toString(),
      if (query.isNotEmpty) 'q': query,
    });
    return AsmrFeedPage.fromJson(await _getJson(uri));
  }

  /// 文章详情：正文 + 已解析的播放源（音频类无源，返回提示文案）。
  Future<AsmrArticleDetail> asmrArticle({int? id, String? slug}) async {
    final uri =
        Uri.parse('$baseUrl/api/asmr/article').replace(queryParameters: {
      if (id != null) 'id': id.toString(),
      if (slug != null && slug.isNotEmpty) 'slug': slug,
    });
    return AsmrArticleDetail.fromJson(await _getJson(uri));
  }

  // ---- ASMR 第二源：asmrgay（OpenList 文件站，后端 /api/asmr/gay/*） ----

  /// 浏览 OpenList 目录（path 为绝对路径，默认根目录）。
  Future<AsmrFeedPage> asmrGayList({String path = '/', int page = 1}) async {
    final uri =
        Uri.parse('$baseUrl/api/asmr/gay/list').replace(queryParameters: {
      'path': path,
      'page': page.toString(),
    });
    return AsmrFeedPage.fromJson(await _getJson(uri));
  }

  /// 解析 asmrgay 单个文件的播放直链。
  Future<AsmrArticleDetail> asmrGayArticle(String path) async {
    final uri = Uri.parse('$baseUrl/api/asmr/gay/article')
        .replace(queryParameters: {'path': path});
    return AsmrArticleDetail.fromJson(await _getJson(uri));
  }

  /// 双源聚合搜索：source 为 all / asmr1 / asmrgay。
  Future<AsmrSearchResult> asmrSearch({
    required String query,
    String source = 'all',
    int page = 1,
  }) async {
    final uri = Uri.parse('$baseUrl/api/asmr/search').replace(queryParameters: {
      'q': query,
      'source': source,
      'page': page.toString(),
    });
    return AsmrSearchResult.fromJson(await _getJson(uri));
  }

  // ---- Telegram（用户账号，后端 /api/telegram/*） ----

  /// Telegram 请求统一入口：非 200 时解析后端 error/code/retry_after_seconds。
  Future<Map<String, dynamic>> _telegramSend(
    String method,
    Uri uri, {
    Map<String, dynamic>? body,
  }) async {
    final response = switch (method) {
      'GET' => await _http.get(uri, headers: _headers),
      'POST' => await _http.post(
          uri,
          headers: _headers,
          body: jsonEncode(body ?? const <String, dynamic>{}),
        ),
      'DELETE' => await _http.delete(uri, headers: _headers),
      _ => throw ArgumentError.value(method, 'method'),
    };
    if (response.statusCode == 200) {
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    var message = 'Request failed';
    var code = '';
    var retryAfter = 0;
    try {
      final error = jsonDecode(response.body);
      if (error is Map<String, dynamic>) {
        message = error['error'] as String? ?? message;
        code = error['code'] as String? ?? '';
        retryAfter = (error['retry_after_seconds'] as num?)?.toInt() ?? 0;
      }
    } catch (_) {}
    throw TelegramApiException(
      statusCode: response.statusCode,
      code: code,
      message: message,
      retryAfterSeconds: retryAfter,
    );
  }

  Future<TelegramStatus> telegramStatus() async {
    return TelegramStatus.fromJson(
        await _telegramSend('GET', Uri.parse('$baseUrl/api/telegram/status')));
  }

  /// 保存 api_id/api_hash 或机器人用户名（只传需要修改的字段）。
  Future<TelegramStatus> telegramConfigure({
    int? apiId,
    String? apiHash,
    String? botUsername,
  }) async {
    final body = <String, dynamic>{
      if (apiId != null && apiId > 0) 'api_id': apiId,
      if (apiHash != null && apiHash.isNotEmpty) 'api_hash': apiHash,
      if (botUsername != null) 'bot_username': botUsername,
    };
    return TelegramStatus.fromJson(await _telegramSend(
        'POST', Uri.parse('$baseUrl/api/telegram/config'),
        body: body));
  }

  Future<TelegramStatus> telegramLoginStart({
    required int apiId,
    required String apiHash,
    required String phone,
  }) async {
    return TelegramStatus.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/login/start'),
      body: {'api_id': apiId, 'api_hash': apiHash, 'phone': phone},
    ));
  }

  Future<TelegramStatus> telegramLoginCode(String code) async {
    return TelegramStatus.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/login/code'),
      body: {'code': code},
    ));
  }

  Future<TelegramStatus> telegramLoginPassword(String password) async {
    return TelegramStatus.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/login/password'),
      body: {'password': password},
    ));
  }

  /// 导入 session.json（原始会话字节的 base64）并验证登录。
  Future<TelegramStatus> telegramImportSession({
    required int apiId,
    required String apiHash,
    required String sessionBase64,
    String phone = '',
    String botUsername = '',
  }) async {
    return TelegramStatus.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/session/import'),
      body: {
        'api_id': apiId,
        'api_hash': apiHash,
        'phone': phone,
        'bot_username': botUsername,
        'session_base64': sessionBase64,
      },
    ));
  }

  Future<TelegramStatus> telegramLogout() async {
    return TelegramStatus.fromJson(
        await _telegramSend('POST', Uri.parse('$baseUrl/api/telegram/logout')));
  }

  Future<List<TelegramChannel>> telegramChannels() async {
    final data =
        await _telegramSend('GET', Uri.parse('$baseUrl/api/telegram/channels'));
    final raw = data['channels'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map<String, dynamic>>()
        .map(TelegramChannel.fromJson)
        .toList();
  }

  Future<TelegramMediaPage> telegramMedia(
    int channelId, {
    int offsetId = 0,
    int limit = 30,
    String query = '',
  }) async {
    final uri = Uri.parse('$baseUrl/api/telegram/channels/$channelId/media')
        .replace(queryParameters: {
      if (offsetId > 0) 'offset_id': offsetId.toString(),
      if (query.trim().isNotEmpty) 'q': query.trim(),
      'limit': limit.toString(),
    });
    return TelegramMediaPage.fromJson(await _telegramSend('GET', uri));
  }

  /// 频道内媒体搜索；q 为空时等同普通分页。
  Future<TelegramMediaPage> telegramMediaSearch(
    int channelId,
    String query, {
    int offsetId = 0,
    int limit = 30,
  }) {
    return telegramMedia(channelId,
        offsetId: offsetId, limit: limit, query: query);
  }

  Future<TelegramSearchPage> telegramSearch(
    String query, {
    String offset = '',
  }) async {
    final uri = Uri.parse('$baseUrl/api/telegram/search').replace(
      queryParameters: {
        'q': query,
        if (offset.isNotEmpty) 'offset': offset,
      },
    );
    return TelegramSearchPage.fromJson(await _telegramSend('GET', uri));
  }

  Future<TelegramLinkDetail> telegramResolveLink(String url) async {
    final uri = Uri.parse('$baseUrl/api/telegram/link')
        .replace(queryParameters: {'url': url});
    return TelegramLinkDetail.fromJson(await _telegramSend('GET', uri));
  }

  Future<TelegramSubscriptionsResult> telegramSubscriptions() async {
    return TelegramSubscriptionsResult.fromJson(await _telegramSend(
        'GET', Uri.parse('$baseUrl/api/telegram/subscriptions')));
  }

  Future<TelegramSubscription> telegramSubscribe({
    required int channelId,
    String username = '',
  }) async {
    return TelegramSubscription.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/subscriptions'),
      body: {
        'channel_id': channelId,
        if (username.isNotEmpty) 'username': username,
      },
    ));
  }

  Future<void> telegramUnsubscribe(int channelId) async {
    await _telegramSend(
        'DELETE', Uri.parse('$baseUrl/api/telegram/subscriptions/$channelId'));
  }

  Future<TelegramJoinResult> telegramJoinChannel(
    int channelId, {
    bool confirm = false,
    String username = '',
  }) async {
    return TelegramJoinResult.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/channels/$channelId/join'),
      body: {
        'confirm': confirm,
        if (username.isNotEmpty) 'username': username,
      },
    ));
  }

  Future<TelegramJoinQuota> telegramJoinQuota() async {
    return TelegramJoinQuota.fromJson(await _telegramSend(
        'GET', Uri.parse('$baseUrl/api/telegram/join/quota')));
  }

  Future<TelegramJoinQuota> telegramSetJoinLimit(int dailyLimit) async {
    return TelegramJoinQuota.fromJson(await _telegramSend(
      'POST',
      Uri.parse('$baseUrl/api/telegram/join/config'),
      body: {'daily_limit': dailyLimit},
    ));
  }

  String telegramUrl(String path) => telegramAbsoluteUrl(baseUrl, path);
}
