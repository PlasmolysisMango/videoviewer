import 'package:flutter/material.dart';

import '../../api/asmr_models.dart';
import '../../api/client.dart';
import '../../services/backend_launcher.dart';
import '../../services/logger.dart';
import '../../widgets/common_ui.dart';
import 'asmr_feed_list.dart';
import 'asmr_gay_browse.dart';
import 'asmr_search_screen.dart';

/// ASMR 专区主页：分类（助眠视频/音频）+ 高频创作者标签 + 信息流。
class AsmrSectionScreen extends StatefulWidget {
  const AsmrSectionScreen({super.key});

  @override
  State<AsmrSectionScreen> createState() => _AsmrSectionScreenState();
}

class _AsmrSectionScreenState extends State<AsmrSectionScreen> {
  late final JavDBClient _client =
      JavDBClient(BackendLauncher.baseUrl);

  AsmrHome? _home;
  bool _loading = true;
  String? _error;

  int? _categoryId;
  int? _tagId;
  int _feedSeq = 0;

  /// 当前浏览源：asmr1（文章站）或 asmrgay（OpenList 文件站）。
  String _source = 'asmr1';

  @override
  void initState() {
    super.initState();
    _loadHome();
  }

  Future<void> _loadHome() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final home = await _client.asmrHome();
      if (!mounted) return;
      setState(() {
        _home = home;
        _categoryId ??=
            home.categories.isNotEmpty ? home.categories.first.id : null;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
      AppLogger.error('Failed to load asmr home', e);
    }
  }

  void _selectCategory(int id) {
    if (_categoryId == id) return;
    setState(() {
      _categoryId = id;
      _tagId = null;
      _feedSeq++;
    });
  }

  void _selectTag(int? id) {
    if (_tagId == id) return;
    setState(() {
      _tagId = id;
      _feedSeq++;
    });
  }

  Future<void> _pickTag() async {
    final tag = await showAsmrTagSheet(context, _client);
    if (tag != null && mounted) _selectTag(tag.id);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.hearing, color: Theme.of(context).colorScheme.primary),
            const SizedBox(width: 8),
            const Text('ASMR 专区'),
          ],
        ),
        actions: [
          IconButton(
            tooltip: '搜索',
            icon: const Icon(Icons.search),
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute(
                  builder: (_) => AsmrSearchScreen(client: _client)),
            ),
          ),
        ],
      ),
      body: Column(
        children: [
          // 源切换常驻：asmr1 文章流 / asmrgay 文件目录
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
            child: SizedBox(
              width: double.infinity,
              child: SegmentedButton<String>(
                segments: const [
                  ButtonSegment(
                    value: 'asmr1',
                    label: Text('asmr1.cc'),
                    icon: Icon(Icons.article_outlined, size: 18),
                  ),
                  ButtonSegment(
                    value: 'asmrgay',
                    label: Text('基佬中心'),
                    icon: Icon(Icons.folder_outlined, size: 18),
                  ),
                ],
                selected: {_source},
                showSelectedIcon: false,
                onSelectionChanged: (selection) =>
                    setState(() => _source = selection.first),
              ),
            ),
          ),
          Expanded(
            child: _source == 'asmr1'
                ? _buildAsmr1(context)
                : AsmrGayBrowseView(
                    key: const ValueKey('asmrgay-root'),
                    client: _client,
                    path: '/',
                  ),
          ),
        ],
      ),
    );
  }

  Widget _buildAsmr1(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) {
      return ErrorRetryView(error: _error!, onRetry: _loadHome);
    }
    return _buildBody(context);
  }

  Widget _buildBody(BuildContext context) {
    final home = _home!;
    if (home.categories.isEmpty) {
      return Center(
        child: Text('暂无分类',
            style: TextStyle(color: Theme.of(context).hintColor)),
      );
    }
    final categoryId = _categoryId ?? home.categories.first.id;
    return Column(
      children: [
        SizedBox(
          height: 52,
          child: ListView.separated(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(16, 10, 16, 0),
            itemCount: home.categories.length,
            separatorBuilder: (_, __) => const SizedBox(width: 8),
            itemBuilder: (context, index) {
              final category = home.categories[index];
              return ChoiceChip(
                label: Text('${category.name} ${category.count}'),
                selected: category.id == categoryId,
                onSelected: (_) => _selectCategory(category.id),
              );
            },
          ),
        ),
        SizedBox(
          height: 48,
          child: ListView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(16, 6, 16, 0),
            children: [
              Padding(
                padding: const EdgeInsets.only(right: 8),
                child: ChoiceChip(
                  label: const Text('全部'),
                  selected: _tagId == null,
                  visualDensity: VisualDensity.compact,
                  onSelected: (_) => _selectTag(null),
                ),
              ),
              for (final tag in home.tags.take(30))
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: ChoiceChip(
                    label: Text(tag.name),
                    selected: tag.id == _tagId,
                    visualDensity: VisualDensity.compact,
                    onSelected: (_) => _selectTag(tag.id),
                  ),
                ),
              Padding(
                padding: const EdgeInsets.only(right: 16),
                child: ActionChip(
                  avatar: const Icon(Icons.more_horiz, size: 16),
                  label: const Text('更多标签'),
                  visualDensity: VisualDensity.compact,
                  onPressed: _pickTag,
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 4),
        Expanded(
          child: AsmrFeedList(
            key: ValueKey('$categoryId-$_tagId-$_feedSeq'),
            client: _client,
            load: (page) => _client.asmrFeed(
              page: page,
              category: categoryId,
              tag: _tagId,
            ),
          ),
        ),
      ],
    );
  }
}

/// 标签选择面板：按作品数降序分页 + 名称搜索。
Future<AsmrTag?> showAsmrTagSheet(BuildContext context, JavDBClient client) {
  return showModalBottomSheet<AsmrTag>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (context) => _AsmrTagSheet(client: client),
  );
}

class _AsmrTagSheet extends StatefulWidget {
  final JavDBClient client;

  const _AsmrTagSheet({required this.client});

  @override
  State<_AsmrTagSheet> createState() => _AsmrTagSheetState();
}

class _AsmrTagSheetState extends State<_AsmrTagSheet> {
  final TextEditingController _controller = TextEditingController();
  final ScrollController _scroll = ScrollController();

  List<AsmrTag> _tags = [];
  int _page = 1;
  bool _hasNext = false;
  bool _loading = true;
  bool _loadingMore = false;
  String? _error;
  int _seq = 0;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScroll);
    _load();
  }

  @override
  void dispose() {
    _scroll
      ..removeListener(_onScroll)
      ..dispose();
    _controller.dispose();
    super.dispose();
  }

  void _onScroll() {
    if (_scroll.position.extentAfter < 400) _loadMore();
  }

  Future<void> _load() async {
    final seq = ++_seq;
    setState(() {
      _loading = true;
      _error = null;
      _tags = [];
      _page = 1;
      _hasNext = false;
    });
    try {
      final page = await widget.client
          .asmrTags(query: _controller.text.trim(), page: 1);
      if (!mounted || seq != _seq) return;
      setState(() {
        _tags = page.items;
        _page = page.page;
        _hasNext = page.hasNext;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _loadMore() async {
    if (_loading || _loadingMore || !_hasNext) return;
    final seq = _seq;
    setState(() => _loadingMore = true);
    try {
      final page = await widget.client.asmrTags(
        query: _controller.text.trim(),
        page: _page + 1,
      );
      if (!mounted || seq != _seq) return;
      setState(() {
        _tags = [..._tags, ...page.items];
        _page = page.page > _page ? page.page : _page + 1;
        _hasNext = page.hasNext;
        _loadingMore = false;
      });
    } catch (_) {
      if (!mounted || seq != _seq) return;
      setState(() => _loadingMore = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final height = MediaQuery.sizeOf(context).height * 0.7;
    return SizedBox(
      height: height,
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: TextField(
              controller: _controller,
              textInputAction: TextInputAction.search,
              decoration: InputDecoration(
                hintText: '搜索创作者/标签',
                prefixIcon: const Icon(Icons.search),
                isDense: true,
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(12),
                ),
              ),
              onSubmitted: (_) => _load(),
            ),
          ),
          Expanded(child: _buildList(context)),
        ],
      ),
    );
  }

  Widget _buildList(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) return ErrorRetryView(error: _error!, onRetry: _load);
    if (_tags.isEmpty) {
      return Center(
        child: Text('未找到标签',
            style: TextStyle(color: Theme.of(context).hintColor)),
      );
    }
    return ListView.builder(
      controller: _scroll,
      itemCount: _tags.length + 1,
      itemBuilder: (context, index) {
        if (index == _tags.length) {
          if (_loadingMore) {
            return const Padding(
              padding: EdgeInsets.symmetric(vertical: 16),
              child: Center(
                child: SizedBox(
                  width: 20,
                  height: 20,
                  child: CircularProgressIndicator(strokeWidth: 2.2),
                ),
              ),
            );
          }
          if (!_hasNext) return const SizedBox(height: 16);
          return const SizedBox(height: 8);
        }
        final tag = _tags[index];
        return ListTile(
          dense: true,
          title: Text(tag.name),
          trailing: Text('${tag.count}',
              style: TextStyle(
                  fontSize: 12, color: Theme.of(context).hintColor)),
          onTap: () => Navigator.pop(context, tag),
        );
      },
    );
  }
}