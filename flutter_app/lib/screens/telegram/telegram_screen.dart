import 'package:flutter/material.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../services/backend_launcher.dart';
import '../../services/telegram_settings.dart';
import '../../widgets/common_ui.dart';
import 'telegram_link_screen.dart';
import 'telegram_login_screen.dart';
import 'telegram_media_screen.dart';
import 'telegram_search_screen.dart';
import 'telegram_session_import_screen.dart';
import 'telegram_subscriptions_screen.dart';

/// Telegram 入口页：账号状态、极搜搜索、我的订阅与退出登录。
class TelegramScreen extends StatefulWidget {
  const TelegramScreen({super.key});

  @override
  State<TelegramScreen> createState() => _TelegramScreenState();
}

class _TelegramScreenState extends State<TelegramScreen> {
  late final JavDBClient _client = JavDBClient(BackendLauncher.baseUrl);
  final _searchController = TextEditingController();
  TelegramStatus? _status;
  List<TelegramSubscription> _subscriptions = const [];
  bool _loading = true;
  bool _subsLoading = false;
  String? _error;
  String _subsError = '';
  bool _subsDegraded = false;

  @override
  void initState() {
    super.initState();
    _refresh();
  }

  @override
  void dispose() {
    _searchController.dispose();
    super.dispose();
  }

  Future<void> _refresh() async {
    setState(() {
      _loading = _status == null;
      _error = null;
    });
    try {
      final status = await _client.telegramStatus();
      if (!mounted) return;
      setState(() {
        _status = status;
        _loading = false;
      });
      if (status.loggedIn) {
        await _loadSubscriptions();
      } else {
        setState(() {
          _subscriptions = const [];
          _subsError = '';
          _subsDegraded = false;
        });
      }
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _loadSubscriptions() async {
    setState(() {
      _subsLoading = _subscriptions.isEmpty;
      _subsError = '';
    });
    try {
      final result = await _client.telegramSubscriptions();
      if (!mounted) return;
      setState(() {
        _subscriptions = result.subscriptions;
        _subsDegraded = result.degraded;
        _subsError = result.error;
        _subsLoading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _subsError = e.toString();
        _subsLoading = false;
      });
    }
  }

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

  Future<void> _openSearch() async {
    final query = _searchController.text.trim();
    final Widget screen = _looksLikeTelegramLink(query)
        ? TelegramLinkScreen(client: _client, url: query)
        : TelegramSearchScreen(client: _client, initialQuery: query);
    await Navigator.push(
      context,
      MaterialPageRoute(builder: (_) => screen),
    );
    if (mounted) _loadSubscriptions();
  }

  Future<void> _openLinkDialog() async {
    final controller =
        TextEditingController(text: _searchController.text.trim());
    if (!mounted) {
      controller.dispose();
      return;
    }
    final url = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('打开 Telegram 链接'),
        content: TextField(
          controller: controller,
          autofocus: true,
          decoration: const InputDecoration(
            hintText: 't.me/频道/消息 或 tg://...',
          ),
          onSubmitted: (v) => Navigator.pop(ctx, v.trim()),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, controller.text.trim()),
            child: const Text('打开'),
          ),
        ],
      ),
    );
    controller.dispose();
    if (url == null || url.isEmpty || !mounted) return;
    await Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => TelegramLinkScreen(client: _client, url: url),
      ),
    );
    if (mounted) _loadSubscriptions();
  }

  Future<void> _openSubscriptionsManager() async {
    await Navigator.push(
      context,
      MaterialPageRoute(
        builder: (_) => TelegramSubscriptionsScreen(client: _client),
      ),
    );
    if (mounted) _loadSubscriptions();
  }

  Future<void> _openLogin() async {
    final ok = await Navigator.push<bool>(
      context,
      MaterialPageRoute(builder: (_) => const TelegramLoginScreen()),
    );
    if (ok == true && mounted) _refresh();
  }

  Future<void> _openImportSession() async {
    final ok = await Navigator.push<bool>(
      context,
      MaterialPageRoute(builder: (_) => const TelegramSessionImportScreen()),
    );
    if (ok == true && mounted) _refresh();
  }

  Future<void> _openBotDialog() async {
    final saved = await TelegramSettings.loadBotUsername();
    final controller = TextEditingController(text: saved);
    if (!mounted) {
      controller.dispose();
      return;
    }
    final name = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('极搜机器人用户名'),
        content: TextField(
          controller: controller,
          autofocus: true,
          decoration: const InputDecoration(
            hintText: '例如 jisou',
            prefixText: '@',
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, controller.text.trim()),
            child: const Text('保存'),
          ),
        ],
      ),
    );
    controller.dispose();
    if (name == null || !mounted) return;
    try {
      await TelegramSettings.saveBotUsername(_client, name);
      if (!mounted) return;
      _toast('已保存机器人 @${name.replaceFirst(RegExp(r'^@'), '')}');
      _refresh();
    } catch (e) {
      if (mounted) _toast('保存失败: $e');
    }
  }

  Future<void> _logout() async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('退出 Telegram'),
        content: const Text('将注销服务端会话并清除本机会话文件，需要重新登录。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('退出'),
          ),
        ],
      ),
    );
    if (confirm != true || !mounted) return;
    try {
      await _client.telegramLogout();
      if (!mounted) return;
      _toast('已退出 Telegram');
      _refresh();
    } catch (e) {
      if (mounted) _toast('退出失败: $e');
    }
  }

  void _toast(String text) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Telegram'),
        actions: [
          IconButton(
            tooltip: '刷新',
            onPressed: _loading ? null : _refresh,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: _refresh,
        child: ListView(
          physics: const AlwaysScrollableScrollPhysics(),
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
          children: [
            _statusCard(context),
            if (_error != null) ...[
              const SizedBox(height: 10),
              Text(
                _error!,
                style: TextStyle(
                    fontSize: 12, color: Theme.of(context).colorScheme.error),
              ),
            ],
            const SizedBox(height: 16),
            if (_status?.loggedIn == true) ...[
              _searchBox(context),
              const SizedBox(height: 16),
              _subscriptionsHeader(context),
              const SizedBox(height: 8),
              _subscriptionsBody(context),
              const SizedBox(height: 16),
              _entryTile(
                Icons.smart_toy_outlined,
                '机器人用户名',
                _status?.botUsername.isNotEmpty == true
                    ? '@${_status!.botUsername}'
                    : '未设置（搜索前需要填写）',
                _openBotDialog,
              ),
              const SizedBox(height: 12),
              OutlinedButton.icon(
                onPressed: _logout,
                icon: const Icon(Icons.logout, color: Colors.redAccent),
                label: const Text('退出登录',
                    style: TextStyle(color: Colors.redAccent)),
              ),
            ] else ...[
              FilledButton.icon(
                onPressed: _loading ? null : _openLogin,
                icon: const Icon(Icons.login),
                label: const Text('登录 Telegram 账号'),
              ),
              const SizedBox(height: 10),
              OutlinedButton.icon(
                onPressed: _loading ? null : _openImportSession,
                icon: const Icon(Icons.file_open_outlined),
                label: const Text('导入 session.json'),
              ),
              const SizedBox(height: 12),
              _entryTile(
                Icons.smart_toy_outlined,
                '机器人用户名',
                _status?.botUsername.isNotEmpty == true
                    ? '@${_status!.botUsername}'
                    : '未设置（登录后搜索前填写）',
                _openBotDialog,
              ),
              const SizedBox(height: 16),
              Text(
                '使用 api_id / api_hash 登录个人账号。凭证仅保存在本机数据目录，'
                '不会上传到任何第三方服务器。',
                style:
                    TextStyle(fontSize: 12, color: Theme.of(context).hintColor),
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _searchBox(BuildContext context) {
    return TextField(
      controller: _searchController,
      textInputAction: TextInputAction.search,
      onSubmitted: (_) => _openSearch(),
      decoration: InputDecoration(
        hintText: '极搜关键词，或粘贴频道/消息链接',
        prefixIcon: const Icon(Icons.manage_search),
        suffixIcon: IconButton(
          tooltip: '打开 Telegram 链接',
          onPressed: _openLinkDialog,
          icon: const Icon(Icons.link),
        ),
        border: OutlineInputBorder(borderRadius: BorderRadius.circular(12)),
        filled: true,
        fillColor: cardColor(context),
        isDense: true,
      ),
    );
  }

  Widget _subscriptionsHeader(BuildContext context) {
    return Row(
      children: [
        const Text('我的订阅',
            style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700)),
        const Spacer(),
        TextButton.icon(
          onPressed: _openSubscriptionsManager,
          icon: const Icon(Icons.tune, size: 18),
          label: const Text('管理订阅'),
        ),
      ],
    );
  }

  Widget _subscriptionsBody(BuildContext context) {
    final hint = Theme.of(context).hintColor;
    if (_subsLoading) {
      return const Padding(
        padding: EdgeInsets.symmetric(vertical: 24),
        child: Center(child: CircularProgressIndicator()),
      );
    }
    final errorNotice = _subsError.isEmpty
        ? null
        : Container(
            decoration: cardDecoration(context),
            padding: const EdgeInsets.all(14),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  _subsDegraded
                      ? 'Telegram 暂不可用，已显示本地订阅。'
                      : '订阅加载失败：$_subsError',
                  style: TextStyle(
                    fontSize: 12,
                    color: _subsDegraded
                        ? hint
                        : Theme.of(context).colorScheme.error,
                  ),
                ),
                if (_subsDegraded && _subscriptions.isNotEmpty) ...[
                  const SizedBox(height: 6),
                  Text('恢复后可点击右上角刷新重试。',
                      style: TextStyle(fontSize: 11.5, color: hint)),
                ],
              ],
            ),
          );
    if (_subscriptions.isEmpty) {
      if (errorNotice != null) return errorNotice;
      return Container(
        decoration: cardDecoration(context),
        padding: const EdgeInsets.all(16),
        child: Text(
          '还没有订阅频道。\n'
          '在极搜里打开频道链接后点击“加入并订阅”，或在“管理订阅”中开启已加入频道。',
          style: TextStyle(fontSize: 12.5, color: hint, height: 1.5),
        ),
      );
    }
    return Column(
      children: [
        if (errorNotice != null) ...[
          errorNotice,
          const SizedBox(height: 8),
        ],
        for (final sub in _subscriptions) _subscriptionTile(context, sub),
      ],
    );
  }

  Widget _subscriptionTile(BuildContext context, TelegramSubscription sub) {
    final hint = Theme.of(context).hintColor;
    final subscribed = sub.channel;
    final subtitle = [
      if (sub.username.isNotEmpty) '@${sub.username}',
      if (!sub.joined) '已不在账号',
      if (sub.kind.isNotEmpty)
        switch (sub.kind) {
          'supergroup' => '超级群组',
          'group' => '群组',
          'channel' => '频道',
          _ => sub.kind,
        },
    ].where((s) => s.isNotEmpty).join('  ·  ');
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        color: cardColor(context),
        borderRadius: BorderRadius.circular(12),
        child: ListTile(
          shape:
              RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
          leading: Icon(
            sub.kind == 'channel' ? Icons.podcasts : Icons.groups_rounded,
            color: sub.joined ? Theme.of(context).colorScheme.primary : hint,
          ),
          title: Text(
            sub.title.isNotEmpty ? sub.title : '#${sub.id}',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(fontWeight: FontWeight.w600),
          ),
          subtitle: subtitle.isEmpty
              ? null
              : Text(
                  subtitle,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: hint),
                ),
          trailing: const Icon(Icons.chevron_right),
          onTap: () async {
            if (!sub.joined) {
              _toast('该频道已不在账号中，请在订阅管理中移除');
              await _openSubscriptionsManager();
              return;
            }
            await Navigator.push(
              context,
              MaterialPageRoute(
                builder: (_) => TelegramMediaScreen(
                  client: _client,
                  channel: subscribed,
                ),
              ),
            );
            if (mounted) _loadSubscriptions();
          },
        ),
      ),
    );
  }

  Widget _statusCard(BuildContext context) {
    if (_loading && _status == null) {
      return const Padding(
        padding: EdgeInsets.symmetric(vertical: 24),
        child: Center(child: CircularProgressIndicator()),
      );
    }
    final status = _status;
    final theme = Theme.of(context);
    final loggedIn = status?.loggedIn == true;
    final title = loggedIn
        ? (status?.user?.displayName ?? '已登录')
        : (status?.configured == true ? '未登录' : '未配置账号');
    final subtitle = loggedIn
        ? [
            if (status?.running == true) '连接中',
            if (status?.user?.username.isNotEmpty == true)
              '@${status!.user!.username}',
          ].where((s) => s.isNotEmpty).join('  ·  ')
        : (status?.error.isNotEmpty == true
            ? status!.error
            : (status?.configured == true
                ? '已保存 api_id，请完成登录'
                : '登录后可搜索、订阅频道并播放媒体'));
    return Container(
      decoration: cardDecoration(context),
      padding: const EdgeInsets.all(16),
      child: Row(
        children: [
          CircleAvatar(
            radius: 24,
            backgroundColor: loggedIn
                ? theme.colorScheme.primary.withValues(alpha: 0.15)
                : theme.hintColor.withValues(alpha: 0.12),
            child: Icon(
              loggedIn ? Icons.telegram : Icons.person_outline,
              color: loggedIn ? theme.colorScheme.primary : theme.hintColor,
            ),
          ),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(title,
                    style: const TextStyle(
                        fontSize: 16, fontWeight: FontWeight.w700)),
                const SizedBox(height: 4),
                Text(
                  subtitle,
                  maxLines: 3,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: theme.hintColor),
                ),
              ],
            ),
          ),
          IconButton(
            tooltip: '刷新状态',
            onPressed: _refresh,
            icon: const Icon(Icons.sync),
          ),
        ],
      ),
    );
  }

  Widget _entryTile(
      IconData icon, String title, String subtitle, VoidCallback onTap) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Material(
        color: cardColor(context),
        borderRadius: BorderRadius.circular(12),
        child: ListTile(
          shape:
              RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
          leading: Icon(icon),
          title:
              Text(title, style: const TextStyle(fontWeight: FontWeight.w600)),
          subtitle: Text(subtitle,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style:
                  TextStyle(fontSize: 12, color: Theme.of(context).hintColor)),
          trailing: const Icon(Icons.chevron_right),
          onTap: onTap,
        ),
      ),
    );
  }
}
