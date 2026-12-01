import 'package:flutter/material.dart';

import '../../api/client.dart';
import 'asmr_feed_list.dart';

/// ASMR 搜索：按标题/创作者关键词检索全站内容。
class AsmrSearchScreen extends StatefulWidget {
  final JavDBClient client;

  const AsmrSearchScreen({super.key, required this.client});

  @override
  State<AsmrSearchScreen> createState() => _AsmrSearchScreenState();
}

class _AsmrSearchScreenState extends State<AsmrSearchScreen> {
  final TextEditingController _controller = TextEditingController();
  String _query = '';

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _submit(String value) {
    final query = value.trim();
    if (query.isEmpty || query == _query) return;
    setState(() => _query = query);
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
      body: _query.isEmpty
          ? Center(
              child: Text('输入关键词搜索 ASMR 内容',
                  style: TextStyle(color: Theme.of(context).hintColor)),
            )
          : AsmrFeedList(
              key: ValueKey(_query),
              client: widget.client,
              emptyText: '没有找到「$_query」',
              load: (page) =>
                  widget.client.asmrFeed(page: page, query: _query),
            ),
    );
  }
}