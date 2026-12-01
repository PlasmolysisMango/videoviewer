import 'package:flutter/material.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../widgets/common_ui.dart';
import 'telegram_media_screen.dart';

/// 已加入频道/超级群组列表；点击进入媒体浏览。
class TelegramChannelsScreen extends StatefulWidget {
  final JavDBClient client;

  const TelegramChannelsScreen({super.key, required this.client});

  @override
  State<TelegramChannelsScreen> createState() => _TelegramChannelsScreenState();
}

class _TelegramChannelsScreenState extends State<TelegramChannelsScreen> {
  List<TelegramChannel> _channels = const [];
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = _channels.isEmpty;
      _error = null;
    });
    try {
      final channels = await widget.client.telegramChannels();
      if (!mounted) return;
      setState(() {
        _channels = channels;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Telegram 频道'),
        actions: [
          IconButton(
            tooltip: '刷新',
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: _buildBody(context),
    );
  }

  Widget _buildBody(BuildContext context) {
    if (_loading) return const Center(child: CircularProgressIndicator());
    if (_error != null) {
      return ErrorRetryView(error: _error!, onRetry: _load);
    }
    if (_channels.isEmpty) {
      return RefreshIndicator(
        onRefresh: _load,
        child: ListView(
          children: [
            const SizedBox(height: 120),
            Center(
              child: Text('没有找到已加入的频道',
                  style: TextStyle(color: Theme.of(context).hintColor)),
            ),
          ],
        ),
      );
    }
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView.separated(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
        itemCount: _channels.length,
        separatorBuilder: (_, __) => const SizedBox(height: 8),
        itemBuilder: (context, index) {
          final channel = _channels[index];
          final IconData icon;
          switch (channel.kind) {
            case 'supergroup':
              icon = Icons.groups_rounded;
              break;
            case 'group':
              icon = Icons.forum_outlined;
              break;
            default:
              icon = Icons.podcasts;
          }
          final subtitle = [
            if (channel.username.isNotEmpty) '@${channel.username}',
            switch (channel.kind) {
              'supergroup' => '超级群组',
              'group' => '群组',
              'channel' => '频道',
              _ => '',
            },
          ].where((s) => s.isNotEmpty).join('  ·  ');
          return Material(
            color: cardColor(context),
            borderRadius: BorderRadius.circular(12),
            child: ListTile(
              shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(12)),
              leading: Icon(icon),
              title: Text(
                channel.title.isNotEmpty ? channel.title : '#${channel.id}',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontWeight: FontWeight.w600),
              ),
              subtitle: subtitle.isEmpty
                  ? null
                  : Text(subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                          fontSize: 12, color: Theme.of(context).hintColor)),
              trailing: const Icon(Icons.chevron_right),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute(
                  builder: (_) => TelegramMediaScreen(
                    client: widget.client,
                    channel: channel,
                  ),
                ),
              ),
            ),
          );
        },
      ),
    );
  }
}
