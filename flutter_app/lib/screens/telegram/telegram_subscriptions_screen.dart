import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../widgets/common_ui.dart';
import 'telegram_media_screen.dart';

/// 订阅管理：列出全部已加入频道，可预览内容并开关订阅，展示/调整加入频道配额。
class TelegramSubscriptionsScreen extends StatefulWidget {
  final JavDBClient client;

  const TelegramSubscriptionsScreen({super.key, required this.client});

  @override
  State<TelegramSubscriptionsScreen> createState() =>
      _TelegramSubscriptionsScreenState();
}

class _TelegramSubscriptionsScreenState
    extends State<TelegramSubscriptionsScreen> {
  final _searchController = TextEditingController();
  List<TelegramChannel> _channels = const [];
  Set<int> _subscribed = {};
  List<TelegramSubscription> _orphans = const [];
  TelegramJoinQuota? _quota;
  final Set<int> _busy = {};
  bool _loading = true;
  String? _error;
  String _filter = '';

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _searchController.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _loading = _channels.isEmpty;
      _error = null;
    });
    try {
      final channels = await widget.client.telegramChannels();
      final subs = await widget.client.telegramSubscriptions();
      TelegramJoinQuota? quota;
      try {
        quota = await widget.client.telegramJoinQuota();
      } catch (_) {}

      if (!mounted) return;
      final joinedIds = channels.map((c) => c.id).toSet();
      setState(() {
        _channels = channels;
        _subscribed = subs.subscriptions.map((sub) => sub.id).toSet();
        _orphans = subs.subscriptions
            .where((sub) => !joinedIds.contains(sub.id))
            .toList();
        _quota = quota;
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

  void _toast(String text) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  Future<void> _toggle(TelegramChannel channel, bool value) async {
    if (_busy.contains(channel.id)) return;
    setState(() => _busy.add(channel.id));
    try {
      if (value) {
        await widget.client.telegramSubscribe(
          channelId: channel.id,
          username: channel.username,
        );
        if (!mounted) return;
        setState(() => _subscribed = {..._subscribed, channel.id});
      } else {
        await widget.client.telegramUnsubscribe(channel.id);
        if (!mounted) return;
        setState(() {
          _subscribed = {..._subscribed}..remove(channel.id);
        });
      }
    } catch (e) {
      if (mounted) _toast('${value ? '订阅' : '取消订阅'}失败: $e');
    } finally {
      if (mounted) setState(() => _busy.remove(channel.id));
    }
  }

  Future<void> _removeOrphan(TelegramSubscription sub) async {
    setState(() => _busy.add(sub.id));
    try {
      await widget.client.telegramUnsubscribe(sub.id);
      if (!mounted) return;
      setState(() {
        _orphans = _orphans.where((s) => s.id != sub.id).toList();
        _subscribed = {..._subscribed}..remove(sub.id);
      });
    } catch (e) {
      if (mounted) _toast('移除失败: $e');
    } finally {
      if (mounted) setState(() => _busy.remove(sub.id));
    }
  }

  Future<void> _editLimit() async {
    final quota = _quota;
    if (quota == null) return;
    final controller = TextEditingController(text: quota.dailyLimit.toString());
    final value = await showDialog<int>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('每日加入上限'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            TextField(
              controller: controller,
              autofocus: true,
              keyboardType: TextInputType.number,
              inputFormatters: [FilteringTextInputFormatter.digitsOnly],
              decoration: const InputDecoration(
                labelText: '1 - 50',
                helperText: '超过上限后当天不再允许加入频道；冷却固定 60 秒。',
              ),
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () =>
                Navigator.pop(ctx, int.tryParse(controller.text.trim())),
            child: const Text('保存'),
          ),
        ],
      ),
    );
    controller.dispose();
    if (value == null || !mounted) return;
    if (value < 1 || value > 50) {
      _toast('每日上限需在 1 - 50 之间');
      return;
    }
    try {
      final updated = await widget.client.telegramSetJoinLimit(value);
      if (!mounted) return;
      setState(() => _quota = updated);
      _toast('每日上限已设为 $value');
    } catch (e) {
      if (mounted) _toast('保存失败: $e');
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('订阅管理'),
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
    if (_error != null) return ErrorRetryView(error: _error!, onRetry: _load);

    final list = _channels.where((channel) {
      if (_filter.isEmpty) return true;
      final needle = _filter.toLowerCase();
      return channel.title.toLowerCase().contains(needle) ||
          channel.username.toLowerCase().contains(needle);
    }).toList()
      ..sort((a, b) => a.title.compareTo(b.title));

    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
        children: [
          _quotaCard(context),
          if (_orphans.isNotEmpty) ...[
            const SizedBox(height: 16),
            const Text('已不在账号的订阅',
                style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700)),
            const SizedBox(height: 8),
            for (final sub in _orphans) _orphanTile(context, sub),
          ],
          const SizedBox(height: 16),
          TextField(
            controller: _searchController,
            decoration: InputDecoration(
              hintText: '搜索已加入频道 ${_channels.length} 个',
              prefixIcon: const Icon(Icons.search),
              suffixIcon: _filter.isEmpty
                  ? null
                  : IconButton(
                      icon: const Icon(Icons.clear),
                      onPressed: () {
                        _searchController.clear();
                        setState(() => _filter = '');
                      },
                    ),
              border: OutlineInputBorder(
                borderRadius: BorderRadius.circular(12),
              ),
              isDense: true,
            ),
            onChanged: (v) => setState(() => _filter = v.trim()),
          ),
          const SizedBox(height: 12),
          if (list.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 40),
              child: Center(
                child: Text('没有匹配的频道',
                    style: TextStyle(color: Theme.of(context).hintColor)),
              ),
            ),
          for (final channel in list) _channelTile(context, channel),
        ],
      ),
    );
  }

  Widget _quotaCard(BuildContext context) {
    final quota = _quota;
    if (quota == null) {
      return _notice(context, '加入配额暂不可用');
    }
    final hint = Theme.of(context).hintColor;
    final blocked = <String>[
      if (quota.floodWaitSeconds > 0)
        'Telegram 要求等待 ${quota.floodWaitSeconds} 秒',
      if (quota.cooldownSeconds > 0) '冷却中，${quota.cooldownSeconds} 秒后可加入',
      if (quota.remaining <= 0) '今日额度已用完',
      if (quota.busy) '有加入请求进行中',
    ];
    return Container(
      decoration: cardDecoration(context),
      padding: const EdgeInsets.all(14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              const Icon(Icons.speed_rounded, size: 20),
              const SizedBox(width: 8),
              const Text('加入频道配额',
                  style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700)),
              const Spacer(),
              TextButton(
                onPressed: _editLimit,
                child: const Text('调整每日上限'),
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            '今日已加入 ${quota.usedToday} / ${quota.dailyLimit}，'
            '剩余 ${quota.remaining} 次；两次加入至少间隔 60 秒。',
            style: TextStyle(fontSize: 12, color: hint, height: 1.45),
          ),
          if (blocked.isNotEmpty) ...[
            const SizedBox(height: 8),
            Container(
              width: double.infinity,
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
              decoration: BoxDecoration(
                color:
                    Theme.of(context).colorScheme.error.withValues(alpha: 0.08),
                borderRadius: BorderRadius.circular(8),
              ),
              child: Text(
                blocked.join('；'),
                style: TextStyle(
                  fontSize: 12,
                  color: Theme.of(context).colorScheme.error,
                ),
              ),
            ),
          ],
          const SizedBox(height: 6),
          Text(
            '只有手动确认加入时才会调用 Telegram，不会自动加频道。',
            style: TextStyle(fontSize: 11.5, color: hint),
          ),
        ],
      ),
    );
  }

  Widget _notice(BuildContext context, String text) {
    return Container(
      decoration: cardDecoration(context),
      padding: const EdgeInsets.all(14),
      child: Text(text,
          style: TextStyle(fontSize: 12, color: Theme.of(context).hintColor)),
    );
  }

  Widget _orphanTile(BuildContext context, TelegramSubscription sub) {
    final busy = _busy.contains(sub.id);
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        color: cardColor(context),
        borderRadius: BorderRadius.circular(12),
        child: ListTile(
          shape:
              RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
          leading:
              Icon(Icons.link_off, color: Theme.of(context).colorScheme.error),
          title: Text(sub.title.isNotEmpty ? sub.title : '#${sub.id}',
              maxLines: 1, overflow: TextOverflow.ellipsis),
          subtitle:
              const Text('账号已不在该频道，可移除订阅', style: TextStyle(fontSize: 12)),
          trailing: busy
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : IconButton(
                  tooltip: '移除订阅',
                  onPressed: () => _removeOrphan(sub),
                  icon: const Icon(Icons.delete_outline),
                ),
        ),
      ),
    );
  }

  Future<void> _openPreview(TelegramChannel channel) async {
    await Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => TelegramMediaScreen(
          client: widget.client,
          channel: channel,
        ),
      ),
    );
  }

  Widget _channelTile(BuildContext context, TelegramChannel channel) {
    final subscribed = _subscribed.contains(channel.id);
    final busy = _busy.contains(channel.id);
    final hint = Theme.of(context).hintColor;
    final subtitle = [
      if (channel.username.isNotEmpty) '@${channel.username}',
      if (channel.kindLabel.isNotEmpty) channel.kindLabel,
    ].join('  ·  ');
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        color: cardColor(context),
        borderRadius: BorderRadius.circular(12),
        child: ListTile(
          shape:
              RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
          onTap: () => _openPreview(channel),
          leading: Icon(
            channel.kind == 'channel' ? Icons.podcasts : Icons.groups_rounded,
            color: subscribed ? Theme.of(context).colorScheme.primary : hint,
          ),
          title: Text(
            channel.displayName,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(fontWeight: FontWeight.w600),
          ),
          subtitle: Text(
            subtitle,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 12, color: hint),
          ),
          trailing: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              IconButton(
                tooltip: '预览频道内容',
                onPressed: () => _openPreview(channel),
                icon: const Icon(Icons.visibility_outlined),
              ),
              if (busy)
                const Padding(
                  padding: EdgeInsets.symmetric(horizontal: 12),
                  child: SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              else
                Switch(
                  value: subscribed,
                  onChanged: (v) => _toggle(channel, v),
                ),
            ],
          ),
        ),
      ),
    );
  }
}
