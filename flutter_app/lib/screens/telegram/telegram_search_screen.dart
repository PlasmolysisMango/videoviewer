import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../widgets/common_ui.dart';
import 'telegram_link_screen.dart';
import 'telegram_player.dart';

/// 极搜（Telegram inline 机器人）搜索结果；媒体直接播放，链接进入详情。
class TelegramSearchScreen extends StatefulWidget {
  final JavDBClient client;
  final String initialQuery;

  const TelegramSearchScreen({
    super.key,
    required this.client,
    this.initialQuery = '',
  });

  @override
  State<TelegramSearchScreen> createState() => _TelegramSearchScreenState();
}

class _TelegramSearchScreenState extends State<TelegramSearchScreen> {
  final _controller = TextEditingController();
  String _query = '';
  List<TelegramSearchResult> _results = const [];
  String _next = '';
  bool _loading = false;
  bool _loadingMore = false;
  String? _error;
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    final initial = widget.initialQuery.trim();
    if (initial.isNotEmpty) {
      _controller.text = initial;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _search();
      });
    }
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  /// t.me / tg:// / @用户名 视为链接，直接进详情页，不做 inline 搜索。
  bool _looksLikeTelegramLink(String value) {
    final lower = value.toLowerCase();
    if (lower.startsWith('tg://') || lower.startsWith('@')) return true;
    if (lower.contains('t.me/') ||
        lower.startsWith('telegram.me/') ||
        lower.startsWith('telegram.dog/')) {
      return true;
    }
    return false;
  }

  Future<void> _openLink(String url) async {
    await Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => TelegramLinkScreen(client: widget.client, url: url),
      ),
    );
  }

  Future<void> _search({bool more = false}) async {
    if (more) {
      if (_loadingMore) return;
    } else {
      if (_loading) return;
    }
    if (!more) {
      final query = _controller.text.trim();
      if (query.isEmpty) return;
      if (_looksLikeTelegramLink(query)) {
        await _openLink(query);
        return;
      }
      _query = query;
    }
    if (_query.isEmpty) return;
    final seq = ++_seq;
    setState(() {
      if (more) {
        _loadingMore = true;
      } else {
        _loading = true;
        _error = null;
      }
    });
    try {
      final page = await widget.client.telegramSearch(
        _query,
        offset: more ? _next : '',
      );
      if (!mounted || seq != _seq) return;
      setState(() {
        if (more) {
          final seen = _results.map((r) => r.id).toSet();
          _results = [
            ..._results,
            ...page.results.where((r) => !seen.contains(r.id)),
          ];
        } else {
          _results = page.results;
        }
        _next = page.nextOffset;
        _loading = false;
        _loadingMore = false;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() {
        _loading = false;
        _loadingMore = false;
        _error = e.toString();
      });
    }
  }

  void _open(TelegramSearchResult result) {
    if (result.playable) {
      openTelegramStream(
        context,
        client: widget.client,
        title: result.title.isNotEmpty ? result.title : result.fileName,
        streamUrl: result.streamUrl,
        mimeType: result.mimeType,
        fileName: result.fileName,
      );
      return;
    }
    if (result.url.isEmpty) return;
    _openLink(result.url);
  }

  void _copyLink(TelegramSearchResult result) {
    if (result.url.isEmpty) return;
    Clipboard.setData(ClipboardData(text: result.url));
    ScaffoldMessenger.of(context)
        .showSnackBar(const SnackBar(content: Text('链接已复制')));
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: TextField(
          controller: _controller,
          autofocus: true,
          textInputAction: TextInputAction.search,
          decoration: const InputDecoration(
            hintText: '极搜关键词',
            border: InputBorder.none,
          ),
          onSubmitted: (_) => _search(),
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.search),
            onPressed: () => _search(),
          ),
        ],
      ),
      body: _buildBody(context),
    );
  }

  Widget _buildBody(BuildContext context) {
    if (_query.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Text(
            '输入关键词，通过 Telegram 极搜机器人搜索；也可直接粘贴 t.me 链接。\n'
            '结果中的媒体可直接播放，链接点击进入详情，长按复制。',
            textAlign: TextAlign.center,
            style: TextStyle(color: Theme.of(context).hintColor),
          ),
        ),
      );
    }
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) {
      return ErrorRetryView(error: _error!, onRetry: () => _search());
    }
    if (_results.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Text(
            '没有找到「$_query」\n若结果为空，请确认设置页的机器人用户名正确，且该机器人支持 inline 搜索。',
            textAlign: TextAlign.center,
            style: TextStyle(color: Theme.of(context).hintColor),
          ),
        ),
      );
    }
    final showMore = _next.isNotEmpty;
    return ListView.separated(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      itemCount: _results.length + (showMore ? 1 : 0),
      separatorBuilder: (_, __) => const SizedBox(height: 8),
      itemBuilder: (context, index) {
        if (index >= _results.length) {
          return Center(
            child: _loadingMore
                ? const Padding(
                    padding: EdgeInsets.all(12),
                    child: SizedBox(
                      width: 22,
                      height: 22,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    ),
                  )
                : TextButton(
                    onPressed: () => _search(more: true),
                    child: const Text('加载更多'),
                  ),
          );
        }
        return _resultTile(context, _results[index]);
      },
    );
  }

  Widget _resultTile(BuildContext context, TelegramSearchResult result) {
    final hint = Theme.of(context).hintColor;
    final meta = <String>[
      switch (result.kind) {
        'video' => '视频',
        'audio' => '音频',
        'photo' => '图片',
        'link' => '链接',
        _ => result.kind,
      },
      if (formatTelegramSize(result.size).isNotEmpty)
        formatTelegramSize(result.size),
      if (formatTelegramDuration(result.duration).isNotEmpty)
        formatTelegramDuration(result.duration),
    ].where((s) => s.isNotEmpty).join('  ·  ');

    return Material(
      color: cardColor(context),
      borderRadius: BorderRadius.circular(12),
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: () => _open(result),
        onLongPress: result.url.isEmpty ? null : () => _copyLink(result),
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Row(
            children: [
              ClipRRect(
                borderRadius: BorderRadius.circular(8),
                child: SizedBox(
                  width: 64,
                  height: 64,
                  child: result.thumbUrl.isEmpty
                      ? _iconBox(context, result.kind)
                      : CachedNetworkImage(
                          imageUrl: widget.client.telegramUrl(result.thumbUrl),
                          fit: BoxFit.cover,
                          placeholder: (_, __) => Container(
                            color: hint.withValues(alpha: 0.08),
                          ),
                          errorWidget: (_, __, ___) =>
                              _iconBox(context, result.kind),
                        ),
                ),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      result.title.isNotEmpty
                          ? result.title
                          : (result.url.isNotEmpty
                              ? result.url
                              : result.fileName),
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          fontSize: 14, fontWeight: FontWeight.w600),
                    ),
                    if (result.description.isNotEmpty) ...[
                      const SizedBox(height: 2),
                      Text(
                        result.description,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11.5, color: hint),
                      ),
                    ],
                    const SizedBox(height: 4),
                    Text(meta,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11.5, color: hint)),
                  ],
                ),
              ),
              Icon(
                result.playable
                    ? Icons.play_circle_fill_rounded
                    : Icons.open_in_new,
                color: result.playable
                    ? Theme.of(context).colorScheme.primary
                    : hint,
                size: 26,
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _iconBox(BuildContext context, String kind) {
    final icon = switch (kind) {
      'video' => Icons.movie_outlined,
      'audio' => Icons.audiotrack_rounded,
      'photo' => Icons.image_outlined,
      _ => Icons.link,
    };
    return Container(
      color: Theme.of(context).hintColor.withValues(alpha: 0.08),
      child: Icon(icon, color: Theme.of(context).hintColor),
    );
  }
}
