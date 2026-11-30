import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';

import '../api/client.dart';
import '../api/models.dart';
import '../services/backend_launcher.dart';
import '../services/image_url.dart';
import '../widgets/common_ui.dart';
import 'movie_detail_screen.dart';

/// LTX 专区：聚合各数据源的 LTX 无码片源。
/// 条目由后端按站点检索/筛选后交错合并，点击进入统一的影片详情/播放流程。
class LtxScreen extends StatefulWidget {
  const LtxScreen({super.key});

  @override
  State<LtxScreen> createState() => _LtxScreenState();
}

class _LtxScreenState extends State<LtxScreen> {
  static const _pageSize = 20;

  late final JavDBClient _client;
  final _scroll = ScrollController();
  final List<AvVideo> _videos = [];
  List<String> _sources = const [];

  String _source = '';
  int _page = 1;
  int _generation = 0;
  bool _loading = true;
  bool _loadingMore = false;
  bool _exhausted = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _client = JavDBClient(BackendLauncher.baseUrl);
    _scroll.addListener(_onScroll);
    _refresh();
  }

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  void _onScroll() {
    if (!_scroll.hasClients || _loading || _loadingMore || _exhausted) return;
    if (_scroll.position.pixels >= _scroll.position.maxScrollExtent - 400) {
      _loadMore();
    }
  }

  String? get _sourceParam => _source.isEmpty ? null : _source;

  Future<void> _refresh() async {
    final gen = ++_generation;
    setState(() {
      _loading = true;
      _loadingMore = false;
      _exhausted = false;
      _error = null;
      _page = 1;
      _videos.clear();
    });
    if (_scroll.hasClients) _scroll.jumpTo(0);
    try {
      final data = await _client.avLTX(
        page: 1,
        limit: _pageSize,
        source: _sourceParam,
      );
      if (!mounted || gen != _generation) return;
      final videos = _parse(data);
      final sources =
          (data['sources'] as List?)?.cast<String>() ?? const <String>[];
      setState(() {
        _videos.addAll(videos);
        if (sources.isNotEmpty) _sources = sources;
        _loading = false;
        _exhausted = videos.isEmpty;
      });
    } catch (e) {
      if (!mounted || gen != _generation) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _loadMore() async {
    if (_loading || _loadingMore || _exhausted) return;
    final gen = _generation;
    final next = _page + 1;
    setState(() => _loadingMore = true);
    try {
      final data = await _client.avLTX(
        page: next,
        limit: _pageSize,
        source: _sourceParam,
      );
      if (!mounted || gen != _generation) return;
      final videos = _parse(data);
      final seen = _videos.map((v) => v.code).toSet();
      final fresh = videos.where((v) => seen.add(v.code)).toList();
      setState(() {
        _videos.addAll(fresh);
        _page = next;
        _exhausted = videos.isEmpty;
        _loadingMore = false;
      });
    } catch (e) {
      if (!mounted || gen != _generation) return;
      setState(() => _loadingMore = false);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('加载更多失败：$e')),
      );
    }
  }

  static List<AvVideo> _parse(Map<String, dynamic> data) {
    final raw = data['videos'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map<String, dynamic>>()
        .map(AvVideo.fromJson)
        .where((v) => v.code.isNotEmpty)
        .toList();
  }

  void _selectSource(String source) {
    if (_source == source) return;
    setState(() => _source = source);
    _refresh();
  }

  void _open(AvVideo video) {
    Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => MovieDetailScreen(
          movieId: video.code,
          movieNumber: video.code,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('LTX 专区'),
        actions: [
          IconButton(
            tooltip: '刷新',
            icon: const Icon(Icons.refresh),
            onPressed: _loading ? null : _refresh,
          ),
        ],
      ),
      body: Column(
        children: [
          _buildSourceBar(context),
          const Divider(height: 1),
          Expanded(child: _buildBody(context)),
        ],
      ),
    );
  }

  Widget _buildSourceBar(BuildContext context) {
    final entries = <(String, String)>[
      ('', '全部'),
      ..._sources.map((s) => (s, _sourceLabel(s))),
    ];
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      padding: const EdgeInsets.fromLTRB(16, 10, 16, 10),
      child: Row(
        children: [
          for (final (value, label) in entries)
            Padding(
              padding: const EdgeInsets.only(right: 8),
              child: ChoiceChip(
                label: Text(label),
                selected: _source == value,
                visualDensity: VisualDensity.compact,
                onSelected: (_) => _selectSource(value),
              ),
            ),
        ],
      ),
    );
  }

  Widget _buildBody(BuildContext context) {
    if (_loading && _videos.isEmpty) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null && _videos.isEmpty) {
      return ErrorRetryView(error: _error!, onRetry: _refresh);
    }
    return RefreshIndicator(
      onRefresh: _refresh,
      child: _videos.isEmpty ? _buildEmpty(context) : _buildGrid(context),
    );
  }

  Widget _buildEmpty(BuildContext context) {
    final hint = Theme.of(context).hintColor;
    return ListView(
      physics: const AlwaysScrollableScrollPhysics(),
      padding: const EdgeInsets.symmetric(horizontal: 32),
      children: [
        const SizedBox(height: 120),
        Icon(Icons.blur_off, size: 48, color: hint),
        const SizedBox(height: 12),
        const Text(
          '暂未发现 LTX 片源',
          textAlign: TextAlign.center,
          style: TextStyle(fontSize: 15, fontWeight: FontWeight.w600),
        ),
        const SizedBox(height: 6),
        Text(
          '数据来自上游站点（${_sources.isEmpty ? 'JavGG / SEXTB' : _sources.map(_sourceLabel).join(' / ')}）的站内检索；'
          '若站点触发 Cloudflare 验证或暂无更新，可稍后重试。',
          textAlign: TextAlign.center,
          style: TextStyle(fontSize: 12, color: hint, height: 1.5),
        ),
        const SizedBox(height: 16),
        Center(
          child: OutlinedButton.icon(
            onPressed: _refresh,
            icon: const Icon(Icons.refresh, size: 18),
            label: const Text('重新加载'),
          ),
        ),
      ],
    );
  }

  Widget _buildGrid(BuildContext context) {
    return CustomScrollView(
      controller: _scroll,
      physics: const AlwaysScrollableScrollPhysics(),
      slivers: [
        SliverPadding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 0),
          sliver: SliverGrid(
            gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
              maxCrossAxisExtent: 170,
              mainAxisSpacing: 14,
              crossAxisSpacing: 12,
              childAspectRatio: 0.55,
            ),
            delegate: SliverChildBuilderDelegate(
              (context, index) => _LtxCard(
                video: _videos[index],
                onTap: () => _open(_videos[index]),
              ),
              childCount: _videos.length,
            ),
          ),
        ),
        SliverToBoxAdapter(child: _buildFooter(context)),
      ],
    );
  }

  Widget _buildFooter(BuildContext context) {
    if (_loadingMore) {
      return const Padding(
        padding: EdgeInsets.all(20),
        child: Center(child: CircularProgressIndicator()),
      );
    }
    if (_exhausted) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(16, 16, 16, 24),
        child: Center(
          child: Text(
            '没有更多了',
            style: TextStyle(fontSize: 12, color: Theme.of(context).hintColor),
          ),
        ),
      );
    }
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      child: Center(
        child: OutlinedButton(
          onPressed: _loadMore,
          child: const Text('加载更多'),
        ),
      ),
    );
  }
}

class _LtxCard extends StatelessWidget {
  final AvVideo video;
  final VoidCallback onTap;

  const _LtxCard({required this.video, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final hint = Theme.of(context).hintColor;
    final cover = video.coverUrl;
    return InkWell(
      borderRadius: BorderRadius.circular(12),
      onTap: onTap,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: ClipRRect(
              borderRadius: BorderRadius.circular(12),
              child: Stack(
                fit: StackFit.expand,
                children: [
                  if (cover != null && cover.isNotEmpty)
                    CachedNetworkImage(
                      imageUrl: resolveImageUrl(cover),
                      fit: BoxFit.cover,
                      memCacheWidth: 510,
                      placeholder: (_, __) =>
                          Container(color: cardColor(context)),
                      errorWidget: (_, __, ___) => Container(
                        color: cardColor(context),
                        child: const Icon(Icons.movie, size: 40),
                      ),
                    )
                  else
                    Container(
                      color: cardColor(context),
                      child: const Icon(Icons.movie, size: 40),
                    ),
                  Positioned(
                    top: 6,
                    left: 6,
                    child: _badge('LTX', Colors.deepOrange.shade600),
                  ),
                  if (video.source.isNotEmpty)
                    Positioned(
                      top: 6,
                      right: 6,
                      child: _badge(
                        _sourceLabel(video.source),
                        _sourceColor(video.source),
                      ),
                    ),
                ],
              ),
            ),
          ),
          const SizedBox(height: 6),
          Row(
            children: [
              Expanded(
                child: Text(
                  video.code,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w600),
                ),
              ),
              if (video.durationMinutes != null)
                Text(
                  '${video.durationMinutes} 分',
                  style: TextStyle(fontSize: 11, color: hint),
                ),
            ],
          ),
          const SizedBox(height: 2),
          Text(
            video.title,
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 11, color: hint, height: 1.25),
          ),
        ],
      ),
    );
  }

  static Widget _badge(String text, Color color) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
      decoration: BoxDecoration(
        color: color,
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        text,
        style: const TextStyle(
            color: Colors.white, fontSize: 10, fontWeight: FontWeight.w600),
      ),
    );
  }
}

String _sourceLabel(String source) {
  switch (source) {
    case 'javgg':
      return 'JavGG';
    case 'sextb':
      return 'SEXTB';
    case 'missav':
      return 'MissAV';
    case 'jable':
      return 'Jable';
    case 'hohoj':
      return 'HohoJ';
    default:
      return source;
  }
}

Color _sourceColor(String source) {
  switch (source) {
    case 'javgg':
      return Colors.blue.shade700;
    case 'sextb':
      return Colors.purple.shade600;
    default:
      return Colors.grey.shade700;
  }
}