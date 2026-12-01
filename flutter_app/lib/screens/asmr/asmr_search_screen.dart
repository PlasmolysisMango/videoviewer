import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';

import '../../api/asmr_models.dart';
import '../../api/client.dart';
import '../../services/image_url.dart';
import '../../services/logger.dart';
import '../../widgets/common_ui.dart';
import 'asmr_gay_browse.dart';

/// 聚合搜索：同时检索 asmr1.cc 与 asmrgay，按来源分组展示，可切换单源。
class AsmrSearchScreen extends StatefulWidget {
  final JavDBClient client;

  const AsmrSearchScreen({super.key, required this.client});

  @override
  State<AsmrSearchScreen> createState() => _AsmrSearchScreenState();
}

class _AsmrSearchScreenState extends State<AsmrSearchScreen> {
  final TextEditingController _controller = TextEditingController();
  String _query = '';
  String _source = 'all'; // all / asmr1 / asmrgay
  AsmrSearchResult? _result;
  bool _loading = false;
  String? _error;
  int _seq = 0;

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _submit(String value) {
    final query = value.trim();
    if (query.isEmpty) return;
    _query = query;
    _search();
  }

  void _selectSource(String source) {
    if (_source == source) return;
    setState(() => _source = source);
    if (_query.isNotEmpty) _search();
  }

  Future<void> _search() async {
    final seq = ++_seq;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final result = await widget.client.asmrSearch(
        query: _query,
        source: _source,
      );
      if (!mounted || seq != _seq) return;
      setState(() {
        _result = result;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
      AppLogger.error('Failed to search asmr', e);
    }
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
            hintText: '搜索作品 / 创作者',
            border: InputBorder.none,
          ),
          onSubmitted: _submit,
        ),
        actions: [
          IconButton(
            icon: const Icon(Icons.search),
            onPressed: () => _submit(_controller.text),
          ),
        ],
      ),
      body: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
            child: Row(
              children: [
                _sourceChip('全部', 'all'),
                const SizedBox(width: 8),
                _sourceChip('asmr1.cc', 'asmr1'),
                const SizedBox(width: 8),
                _sourceChip('基佬中心', 'asmrgay'),
              ],
            ),
          ),
          Expanded(child: _buildBody(context)),
        ],
      ),
    );
  }

  Widget _sourceChip(String label, String value) {
    return ChoiceChip(
      label: Text(label),
      selected: _source == value,
      visualDensity: VisualDensity.compact,
      onSelected: (_) => _selectSource(value),
    );
  }

  Widget _buildBody(BuildContext context) {
    if (_query.isEmpty) {
      return Center(
        child: Text('输入关键词搜索 ASMR 内容（双源聚合）',
            style: TextStyle(color: Theme.of(context).hintColor)),
      );
    }
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) return ErrorRetryView(error: _error!, onRetry: _search);

    final groups = _result?.groups ?? const <AsmrSearchGroup>[];
    final hasAny = groups.any((g) => g.items.isNotEmpty || g.error.isNotEmpty);
    if (!hasAny) {
      return Center(
        child: Text('没有找到「$_query」',
            style: TextStyle(color: Theme.of(context).hintColor)),
      );
    }

    final children = <Widget>[];
    for (final group in groups) {
      final showHeader = _source == 'all';
      if (showHeader) {
        children.add(Padding(
          padding: const EdgeInsets.fromLTRB(4, 14, 4, 8),
          child: Row(
            children: [
              Text(group.name,
                  style: const TextStyle(
                      fontSize: 14, fontWeight: FontWeight.w700)),
              const SizedBox(width: 8),
              Text('${group.total}',
                  style: TextStyle(
                      fontSize: 12, color: Theme.of(context).hintColor)),
            ],
          ),
        ));
      }
      if (group.error.isNotEmpty) {
        children.add(Padding(
          padding: const EdgeInsets.fromLTRB(4, 4, 4, 8),
          child: Text('该来源检索失败：${group.error}',
              style: TextStyle(
                  fontSize: 12, color: Theme.of(context).colorScheme.error)),
        ));
        continue;
      }
      if (group.items.isEmpty) continue;
      for (final item in group.items) {
        children.add(Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: _SearchTile(
            item: item,
            client: widget.client,
          ),
        ));
      }
    }

    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 24),
      children: children,
    );
  }
}

class _SearchTile extends StatelessWidget {
  final AsmrArticle item;
  final JavDBClient client;

  const _SearchTile({
    required this.item,
    required this.client,
  });

  @override
  Widget build(BuildContext context) {
    if (item.source == 'asmrgay') return _fileTile(context);
    return _articleTile(context);
  }

  Widget _fileTile(BuildContext context) {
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
    final parts = <String>[
      if (item.isDir) '文件夹' else humanSize(item.size),
      if (!item.isDir && item.format.isNotEmpty) item.format.toUpperCase(),
      if (item.publishedAt.isNotEmpty) item.publishedAt.split('T').first,
    ].where((s) => s.isNotEmpty).join('  ·  ');

    return Material(
      color: cardColor(context),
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
        subtitle: Text(parts,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 11.5, color: hint)),
        trailing: Icon(
          item.isDir ? Icons.chevron_right : Icons.play_arrow_rounded,
          color: hint,
        ),
        onTap: () => openAsmrItem(context, item, client),
      ),
    );
  }

  Widget _articleTile(BuildContext context) {
    final cover = item.coverUrl;
    final date = item.publishedAt.split('T').first;
    final tagNames = item.tags.take(2).map((t) => t.name).join(' · ');
    return InkWell(
      borderRadius: BorderRadius.circular(12),
      onTap: () => openAsmrItem(context, item, client),
      child: Container(
        decoration: cardDecoration(context),
        padding: const EdgeInsets.all(8),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            ClipRRect(
              borderRadius: BorderRadius.circular(8),
              child: SizedBox(
                width: 96,
                height: 62,
                child: cover.isNotEmpty
                    ? CachedNetworkImage(
                        imageUrl: resolveImageUrl(cover),
                        fit: BoxFit.cover,
                        memCacheWidth: 288,
                        placeholder: (_, __) =>
                            Container(color: Theme.of(context).dividerColor),
                        errorWidget: (_, __, ___) => Container(
                          color: Theme.of(context).dividerColor,
                          child: const Icon(Icons.image_outlined, size: 22),
                        ),
                      )
                    : Container(
                        color: Theme.of(context).dividerColor,
                        child: const Icon(Icons.image_outlined, size: 22),
                      ),
              ),
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    item.title.isNotEmpty ? item.title : '（无标题）',
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                        fontSize: 13.5,
                        fontWeight: FontWeight.w600,
                        height: 1.3),
                  ),
                  if (tagNames.isNotEmpty) ...[
                    const SizedBox(height: 4),
                    Text(tagNames,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                            fontSize: 11.5,
                            color: Theme.of(context).colorScheme.primary,
                            height: 1.3)),
                  ],
                  if (date.isNotEmpty) ...[
                    const SizedBox(height: 4),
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