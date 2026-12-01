import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';

import '../../api/asmr_models.dart';
import '../../api/client.dart';
import '../../services/image_url.dart';
import '../../services/logger.dart';
import '../../widgets/common_ui.dart';
import 'asmr_article_screen.dart';

/// ASMR 信息流：首屏加载 → 触底续页 → 下拉刷新（与 AACG 列表同一套状态机）。
class AsmrFeedList extends StatefulWidget {
  final JavDBClient client;

  /// 拉取第 page 页（1 起）的回调。
  final Future<AsmrFeedPage> Function(int page) load;

  final String emptyText;

  const AsmrFeedList({
    super.key,
    required this.client,
    required this.load,
    this.emptyText = '暂无内容',
  });

  @override
  State<AsmrFeedList> createState() => _AsmrFeedListState();
}

class _AsmrFeedListState extends State<AsmrFeedList> {
  List<AsmrArticle> _items = [];
  int _page = 1;
  bool _hasNext = false;
  bool _loading = true;
  bool _loadingMore = false;
  String? _error;
  int _loadSeq = 0;

  @override
  void initState() {
    super.initState();
    _reload();
  }

  Future<void> _reload() async {
    final seq = ++_loadSeq;
    setState(() {
      _loading = true;
      _error = null;
      _loadingMore = false;
    });
    try {
      final result = await widget.load(1);
      if (!mounted || seq != _loadSeq) return;
      setState(() {
        _items = result.items;
        _page = result.page;
        _hasNext = result.hasNext;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _loadSeq) return;
      setState(() {
        if (_items.isEmpty) _error = e.toString();
        _loading = false;
      });
      AppLogger.error('Failed to load asmr feed', e);
    }
  }

  Future<void> _loadMore() async {
    if (_loading || _loadingMore || !_hasNext) return;
    final seq = _loadSeq;
    setState(() => _loadingMore = true);
    try {
      final result = await widget.load(_page + 1);
      if (!mounted || seq != _loadSeq) return;
      setState(() {
        _items = [..._items, ...result.items];
        _page = result.page > _page ? result.page : _page + 1;
        _hasNext = result.hasNext;
        _loadingMore = false;
      });
    } catch (e) {
      if (!mounted || seq != _loadSeq) return;
      setState(() => _loadingMore = false);
      AppLogger.warning('Load more asmr feed failed: $e');
    }
  }

  bool _onScroll(ScrollNotification n) {
    if (n.metrics.extentAfter < 800) _loadMore();
    return false;
  }

  @override
  Widget build(BuildContext context) {
    if (_items.isEmpty) {
      if (_loading) return const Center(child: CircularProgressIndicator());
      if (_error != null) {
        return ErrorRetryView(error: _error!, onRetry: _reload);
      }
      return Center(
        child: Column(
          mainAxisAlignment: MainAxisAlignment.center,
          children: [
            Icon(Icons.inbox_outlined,
                size: 56, color: Theme.of(context).hintColor),
            const SizedBox(height: 12),
            Text(widget.emptyText,
                style: TextStyle(color: Theme.of(context).hintColor)),
          ],
        ),
      );
    }
    return RefreshIndicator(
      onRefresh: _reload,
      child: NotificationListener<ScrollNotification>(
        onNotification: _onScroll,
        child: ListView.separated(
          physics: const AlwaysScrollableScrollPhysics(),
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 0),
          itemCount: _items.length + 1,
          separatorBuilder: (_, __) => const SizedBox(height: 10),
          itemBuilder: (context, index) => index == _items.length
              ? _buildFooter(context)
              : _AsmrArticleTile(
                  article: _items[index],
                  client: widget.client,
                ),
        ),
      ),
    );
  }

  Widget _buildFooter(BuildContext context) {
    if (_loadingMore) {
      return const Padding(
        padding: EdgeInsets.symmetric(vertical: 20),
        child: Center(
          child: SizedBox(
            width: 22,
            height: 22,
            child: CircularProgressIndicator(strokeWidth: 2.4),
          ),
        ),
      );
    }
    if (!_hasNext) {
      return Padding(
        padding: const EdgeInsets.symmetric(vertical: 20),
        child: Center(
          child: Text('已加载全部',
              style:
                  TextStyle(fontSize: 12, color: Theme.of(context).hintColor)),
        ),
      );
    }
    return const SizedBox(height: 24);
  }
}

class _AsmrArticleTile extends StatelessWidget {
  final AsmrArticle article;
  final JavDBClient client;

  const _AsmrArticleTile({required this.article, required this.client});

  @override
  Widget build(BuildContext context) {
    final cover = article.coverUrl;
    final date = article.publishedAt.split('T').first;
    final tagNames = article.tags.take(2).map((t) => t.name).join(' · ');
    return InkWell(
      borderRadius: BorderRadius.circular(14),
      onTap: () => pushAsmrArticle(context, article, client),
      child: Container(
        decoration: cardDecoration(context),
        padding: const EdgeInsets.all(10),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: SizedBox(
                width: 112,
                height: 72,
                child: cover.isNotEmpty
                    ? CachedNetworkImage(
                        imageUrl: resolveImageUrl(cover),
                        fit: BoxFit.cover,
                        memCacheWidth: 336,
                        placeholder: (_, __) =>
                            Container(color: Theme.of(context).dividerColor),
                        errorWidget: (_, __, ___) => Container(
                          color: Theme.of(context).dividerColor,
                          child: const Icon(Icons.image_outlined, size: 24),
                        ),
                      )
                    : Container(
                        color: Theme.of(context).dividerColor,
                        child: const Icon(Icons.image_outlined, size: 24),
                      ),
              ),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    article.title.isNotEmpty ? article.title : '（无标题）',
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w600,
                        height: 1.3),
                  ),
                  if (tagNames.isNotEmpty) ...[
                    const SizedBox(height: 5),
                    Text(
                      tagNames,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                          fontSize: 12,
                          color: Theme.of(context).colorScheme.primary,
                          height: 1.3),
                    ),
                  ],
                  if (date.isNotEmpty) ...[
                    const SizedBox(height: 5),
                    Text(date,
                        style: TextStyle(
                            fontSize: 11, color: Theme.of(context).hintColor)),
                  ],
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}