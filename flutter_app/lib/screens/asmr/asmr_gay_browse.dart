import 'package:flutter/material.dart';

import '../../api/asmr_models.dart';
import '../../api/client.dart';
import '../../services/logger.dart';
import '../../widgets/common_ui.dart';
import 'asmr_article_screen.dart';

/// 按条目来源路由：asmrgay 目录进浏览页、媒体文件打开播放详情；
/// asmr1 文章直接进详情页。
void openAsmrItem(BuildContext context, AsmrArticle item, JavDBClient client) {
  if (item.source == 'asmrgay') {
    if (item.isDir) {
      Navigator.push(
        context,
        MaterialPageRoute(
          builder: (_) => AsmrGayBrowseScreen(
            client: client,
            path: item.path,
            title: item.title.isNotEmpty ? item.title : item.path,
          ),
        ),
      );
      return;
    }
    if (!item.playable) {
      ScaffoldMessenger.of(context)
        ..hideCurrentSnackBar()
        ..showSnackBar(const SnackBar(content: Text('该文件不支持在线播放')));
      return;
    }
  }
  pushAsmrArticle(context, item, client);
}

/// asmrgay（OpenList 文件站）目录浏览页：文件夹进入下一级，媒体文件直接播放。
class AsmrGayBrowseScreen extends StatelessWidget {
  final JavDBClient client;
  final String path;
  final String title;

  const AsmrGayBrowseScreen({
    super.key,
    required this.client,
    required this.path,
    required this.title,
  });

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis)),
      body: AsmrGayBrowseView(client: client, path: path),
    );
  }
}

/// 可嵌入（专区首屏即根目录）的目录列表。
class AsmrGayBrowseView extends StatefulWidget {
  final JavDBClient client;
  final String path;

  const AsmrGayBrowseView({super.key, required this.client, required this.path});

  @override
  State<AsmrGayBrowseView> createState() => _AsmrGayBrowseViewState();
}

class _AsmrGayBrowseViewState extends State<AsmrGayBrowseView> {
  final ScrollController _scroll = ScrollController();

  List<AsmrArticle> _items = [];
  int _page = 1;
  bool _hasNext = false;
  bool _loading = true;
  bool _loadingMore = false;
  String? _error;
  String _message = '';
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScroll);
    _load();
  }

  @override
  void didUpdateWidget(covariant AsmrGayBrowseView oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.path != widget.path) _load();
  }

  @override
  void dispose() {
    _scroll
      ..removeListener(_onScroll)
      ..dispose();
    super.dispose();
  }

  void _onScroll() {
    if (_scroll.position.extentAfter < 600) _loadMore();
  }

  Future<void> _load() async {
    final seq = ++_seq;
    setState(() {
      _loading = true;
      _error = null;
      _loadingMore = false;
      _items = [];
      _page = 1;
      _hasNext = false;
      _message = '';
    });
    try {
      final page = await widget.client.asmrGayList(path: widget.path);
      if (!mounted || seq != _seq) return;
      setState(() {
        _items = page.items;
        _page = page.page;
        _hasNext = page.hasNext;
        _message = page.message;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
      AppLogger.error('Failed to load asmrgay dir ${widget.path}', e);
    }
  }

  Future<void> _loadMore() async {
    if (_loading || _loadingMore || !_hasNext) return;
    final seq = _seq;
    setState(() => _loadingMore = true);
    try {
      final page = await widget.client.asmrGayList(
        path: widget.path,
        page: _page + 1,
      );
      if (!mounted || seq != _seq) return;
      setState(() {
        _items = [..._items, ...page.items];
        _page = page.page > _page ? page.page : _page + 1;
        _hasNext = page.hasNext;
        _loadingMore = false;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() => _loadingMore = false);
      AppLogger.warning('Load more asmrgay dir failed: $e');
    }
  }

  void _open(BuildContext context, AsmrArticle item) {
    openAsmrItem(context, item, widget.client);
  }

  @override
  Widget build(BuildContext context) {
    if (_items.isEmpty) {
      if (_loading) return const Center(child: CircularProgressIndicator());
      if (_error != null) {
        return ErrorRetryView(error: _error!, onRetry: _load);
      }
      return Center(
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 32),
          child: Column(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              Icon(Icons.folder_open, size: 48, color: Theme.of(context).hintColor),
              const SizedBox(height: 10),
              Text(
                _message.isNotEmpty ? _message : '该目录暂无内容',
                textAlign: TextAlign.center,
                style: TextStyle(color: Theme.of(context).hintColor),
              ),
            ],
          ),
        ),
      );
    }
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView.separated(
        controller: _scroll,
        physics: const AlwaysScrollableScrollPhysics(),
        padding: const EdgeInsets.fromLTRB(16, 10, 16, 24),
        itemCount: _items.length + 1,
        separatorBuilder: (_, __) => const SizedBox(height: 8),
        itemBuilder: (context, index) {
          if (index == _items.length) return _footer(context);
          final item = _items[index];
          return _tile(context, item);
        },
      ),
    );
  }

  Widget _tile(BuildContext context, AsmrArticle item) {
    final hint = Theme.of(context).hintColor;
    final IconData icon;
    final Color color;
    if (item.isDir) {
      icon = Icons.folder_rounded;
      color = Colors.amber.shade700;
    } else if (item.format == 'audio') {
      icon = Icons.audiotrack_rounded;
      color = Theme.of(context).colorScheme.primary;
    } else {
      icon = Icons.play_circle_fill_rounded;
      color = Theme.of(context).colorScheme.primary;
    }
    final subtitle = <String>[
      if (item.isDir) '文件夹' else humanSize(item.size),
      if (!item.isDir && item.format.isNotEmpty) item.format.toUpperCase(),
      if (item.publishedAt.isNotEmpty) item.publishedAt.split('T').first,
    ].join('  ·  ');

    return Material(
      color: Theme.of(context).colorScheme.surface,
      borderRadius: BorderRadius.circular(12),
      child: ListTile(
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
        dense: true,
        leading: Icon(icon, color: color, size: 26),
        title: Text(
          item.title.isNotEmpty ? item.title : item.path,
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
          style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w600),
        ),
        subtitle: Text(subtitle,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 11.5, color: hint)),
        trailing: Icon(
          item.isDir ? Icons.chevron_right : Icons.play_arrow_rounded,
          color: hint,
        ),
        onTap: () => _open(context, item),
      ),
    );
  }

  Widget _footer(BuildContext context) {
    if (_loadingMore) {
      return const Padding(
        padding: EdgeInsets.symmetric(vertical: 16),
        child: Center(
          child: SizedBox(
              width: 20, height: 20, child: CircularProgressIndicator(strokeWidth: 2.2)),
        ),
      );
    }
    if (!_hasNext) return const SizedBox(height: 12);
    return const SizedBox(height: 20);
  }
}

/// 字节数转可读大小。
String humanSize(int bytes) {
  if (bytes <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  var value = bytes.toDouble();
  var unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  final text = value >= 100 || unit == 0 ? value.toStringAsFixed(0) : value.toStringAsFixed(1);
  return '$text ${units[unit]}';
}