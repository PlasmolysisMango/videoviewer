import 'dart:async';

import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';
import 'package:intl/intl.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../widgets/common_ui.dart';
import '../../widgets/image_viewer.dart';
import 'telegram_player.dart';

/// 频道媒体分页列表；顶部频道内搜索，触底热加载，视频/音频点击播放。
class TelegramMediaScreen extends StatefulWidget {
  final JavDBClient client;
  final TelegramChannel channel;

  const TelegramMediaScreen({
    super.key,
    required this.client,
    required this.channel,
  });

  @override
  State<TelegramMediaScreen> createState() => _TelegramMediaScreenState();
}

class _TelegramMediaScreenState extends State<TelegramMediaScreen> {
  static final _dateFormat = DateFormat('yyyy-MM-dd');

  final _scrollController = ScrollController();
  final _searchController = TextEditingController();
  Timer? _searchTimer;

  List<TelegramMedia> _items = const [];
  int _next = 0;
  int _requestSeq = 0;
  bool _loading = true;
  bool _loadingMore = false;
  String _query = '';
  String? _error;

  @override
  void initState() {
    super.initState();
    _scrollController.addListener(_onScroll);
    _load();
  }

  @override
  void dispose() {
    _searchTimer?.cancel();
    _scrollController.dispose();
    _searchController.dispose();
    super.dispose();
  }

  void _onScroll() {
    if (!_scrollController.hasClients) return;
    if (_scrollController.position.extentAfter < 800) {
      _loadMore();
    }
  }

  Future<void> _load() async {
    final seq = ++_requestSeq;
    final query = _query;
    setState(() {
      _loading = _items.isEmpty;
      _loadingMore = false;
      _error = null;
    });
    try {
      final page = await widget.client.telegramMedia(
        widget.channel.id,
        limit: 30,
        query: query,
      );
      if (!mounted || seq != _requestSeq || query != _query) return;
      setState(() {
        _items = page.items;
        _next = page.nextOffsetId;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _requestSeq || query != _query) return;
      if (_items.isNotEmpty) {
        setState(() => _loading = false);
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('刷新失败: $e')));
        return;
      }
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _loadMore() async {
    if (_loadingMore || _loading || _next <= 0) return;
    final seq = _requestSeq;
    final query = _query;
    setState(() => _loadingMore = true);
    try {
      final page = await widget.client.telegramMedia(
        widget.channel.id,
        offsetId: _next,
        limit: 30,
        query: query,
      );
      if (!mounted) return;
      if (seq != _requestSeq || query != _query) {
        setState(() => _loadingMore = false);
        return;
      }
      final seen = _items.map((m) => m.messageId).toSet();
      setState(() {
        _items = [
          ..._items,
          ...page.items.where((m) => !seen.contains(m.messageId)),
        ];
        _next = page.nextOffsetId == _next ? 0 : page.nextOffsetId;
        if (page.items.isEmpty) _next = 0;
        _loadingMore = false;
      });
    } catch (e) {
      if (!mounted) return;
      if (seq != _requestSeq || query != _query) {
        setState(() => _loadingMore = false);
        return;
      }
      setState(() => _loadingMore = false);
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('加载失败: $e')));
    }
  }

  void _onSearchChanged(String value) {
    _searchTimer?.cancel();
    _searchTimer = Timer(const Duration(milliseconds: 400), () {
      _applyQuery(value.trim());
    });
  }

  void _applyQuery(String query) {
    _searchTimer?.cancel();
    if (!mounted || query == _query) return;
    setState(() {
      _query = query;
      _items = const [];
      _next = 0;
      _loading = true;
      _loadingMore = false;
      _error = null;
    });
    _load();
  }

  void _open(TelegramMedia media) {
    if (media.kind == 'photo') {
      _preview(media);
      return;
    }
    if (!media.playable) return;
    openTelegramStream(
      context,
      client: widget.client,
      title: media.title.isNotEmpty ? media.title : media.fileName,
      streamUrl: media.streamUrl,
      mimeType: media.mimeType,
      fileName: media.fileName,
    );
  }

  void _preview(TelegramMedia media) {
    final photos = _items
        .where((m) =>
            m.kind == 'photo' &&
            (m.streamUrl.isNotEmpty || m.thumbUrl.isNotEmpty))
        .toList();
    final urls = photos
        .map((m) => m.streamUrl.isNotEmpty ? m.streamUrl : m.thumbUrl)
        .toList();
    if (urls.isEmpty) return;
    final index = photos.indexWhere((m) => m.messageId == media.messageId);
    Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => ImageViewerScreen(
          urls: urls,
          initial: index < 0 ? 0 : index,
          resolveUrl: widget.client.telegramUrl,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.channel.title,
            maxLines: 1, overflow: TextOverflow.ellipsis),
        actions: [
          IconButton(
            tooltip: '刷新',
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
        bottom: PreferredSize(
          preferredSize: const Size.fromHeight(56),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 10),
            child: TextField(
              controller: _searchController,
              textInputAction: TextInputAction.search,
              onChanged: _onSearchChanged,
              onSubmitted: (v) => _applyQuery(v.trim()),
              decoration: InputDecoration(
                hintText: '频道内搜索',
                prefixIcon: const Icon(Icons.search, size: 20),
                suffixIcon: ValueListenableBuilder<TextEditingValue>(
                  valueListenable: _searchController,
                  builder: (_, value, __) {
                    if (value.text.isEmpty) return const SizedBox.shrink();
                    return IconButton(
                      tooltip: '清除',
                      icon: const Icon(Icons.clear, size: 18),
                      onPressed: () {
                        _searchTimer?.cancel();
                        _searchController.clear();
                        _applyQuery('');
                      },
                    );
                  },
                ),
                isDense: true,
                filled: true,
                fillColor: cardColor(context),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(10),
                  borderSide: BorderSide.none,
                ),
              ),
            ),
          ),
        ),
      ),
      body: _buildBody(context),
    );
  }

  Widget _buildBody(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) return ErrorRetryView(error: _error!, onRetry: _load);
    if (_items.isEmpty) {
      return RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          physics: const AlwaysScrollableScrollPhysics(),
          children: [
            const SizedBox(height: 120),
            Center(
              child: Text(
                _query.isEmpty ? '该频道暂无媒体' : '没有找到与「$_query」相关的媒体',
                style: TextStyle(color: Theme.of(context).hintColor),
              ),
            ),
          ],
        ),
      );
    }
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView.separated(
        controller: _scrollController,
        physics: const AlwaysScrollableScrollPhysics(),
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
        itemCount: _items.length + (_loadingMore ? 1 : 0),
        separatorBuilder: (_, __) => const SizedBox(height: 8),
        itemBuilder: (context, index) {
          if (index >= _items.length) {
            return const Padding(
              padding: EdgeInsets.all(12),
              child: Center(
                child: SizedBox(
                  width: 22,
                  height: 22,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              ),
            );
          }
          return _mediaTile(context, _items[index]);
        },
      ),
    );
  }

  Widget _mediaTile(BuildContext context, TelegramMedia media) {
    final hint = Theme.of(context).hintColor;
    final meta = <String>[
      switch (media.kind) {
        'video' => '视频',
        'audio' => '音频',
        'photo' => '图片',
        _ => media.kind,
      },
      if (formatTelegramSize(media.size).isNotEmpty)
        formatTelegramSize(media.size),
      if (formatTelegramDuration(media.duration).isNotEmpty)
        formatTelegramDuration(media.duration),
      if (media.date > 0)
        _dateFormat
            .format(DateTime.fromMillisecondsSinceEpoch(media.date * 1000)),
    ].where((s) => s.isNotEmpty).join('  ·  ');

    final thumbPath =
        media.thumbUrl.isNotEmpty ? media.thumbUrl : media.streamUrl;
    return Material(
      color: cardColor(context),
      borderRadius: BorderRadius.circular(12),
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: () => _open(media),
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.center,
            children: [
              ClipRRect(
                borderRadius: BorderRadius.circular(8),
                child: SizedBox(
                  width: 64,
                  height: 64,
                  child: thumbPath.isEmpty
                      ? _iconBox(context, media)
                      : CachedNetworkImage(
                          imageUrl: widget.client.telegramUrl(thumbPath),
                          fit: BoxFit.cover,
                          placeholder: (_, __) => Container(
                            color: hint.withValues(alpha: 0.08),
                            child: Icon(Icons.image_outlined, color: hint),
                          ),
                          errorWidget: (_, __, ___) => _iconBox(context, media),
                        ),
                ),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      media.title.isNotEmpty
                          ? media.title
                          : (media.fileName.isNotEmpty
                              ? media.fileName
                              : '消息 #${media.messageId}'),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          fontSize: 14, fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      meta,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11.5, color: hint),
                    ),
                  ],
                ),
              ),
              if (media.playable)
                Icon(
                  media.kind == 'photo'
                      ? Icons.open_in_full
                      : Icons.play_circle_fill_rounded,
                  color: Theme.of(context).colorScheme.primary,
                  size: 28,
                ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _iconBox(BuildContext context, TelegramMedia media) {
    final icon = switch (media.kind) {
      'video' => Icons.movie_outlined,
      'audio' => Icons.audiotrack_rounded,
      'photo' => Icons.image_outlined,
      _ => Icons.attach_file,
    };
    return Container(
      color: Theme.of(context).hintColor.withValues(alpha: 0.08),
      child: Icon(icon, color: Theme.of(context).hintColor),
    );
  }
}
