import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../providers/auth_provider.dart';
import '../providers/user_state_provider.dart';
import '../services/logger.dart';
import '../services/sync_service.dart';

/// 多端同步设置：门户账号登录、同步开关、换绑与立即同步。
class SyncSettingsScreen extends StatefulWidget {
  const SyncSettingsScreen({super.key});

  @override
  State<SyncSettingsScreen> createState() => _SyncSettingsScreenState();
}

class _SyncSettingsScreenState extends State<SyncSettingsScreen> {
  late final TextEditingController _baseCtrl;
  final _userCtrl = TextEditingController();
  final _passCtrl = TextEditingController();
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _baseCtrl =
        TextEditingController(text: context.read<SyncService>().portalBase);
  }

  @override
  void dispose() {
    _baseCtrl.dispose();
    _userCtrl.dispose();
    _passCtrl.dispose();
    super.dispose();
  }

  Future<void> _login(SyncService sync) async {
    final user = _userCtrl.text.trim();
    final pass = _passCtrl.text;
    if (user.isEmpty || pass.isEmpty) {
      _toast('请输入门户用户名和密码');
      return;
    }
    setState(() => _busy = true);
    try {
      await sync.login(_baseCtrl.text, user, pass);
      if (!mounted) return;
      if (sync.error != null) {
        _toast(sync.error!);
      } else {
        _passCtrl.clear();
        await context.read<AuthProvider>().refreshBackendStatus();
        _toast('登录成功，已开始同步');
      }
    } catch (e) {
      AppLogger.warning('Portal login failed: $e');
      _toast(_loginError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  static String _loginError(Object e) {
    final msg = e.toString();
    if (msg.contains('SocketException') ||
        msg.contains('Failed host lookup') ||
        msg.contains('Connection refused')) {
      return '无法连接门户，请检查网络与地址';
    }
    return msg.isEmpty ? '登录失败' : msg;
  }

  Future<void> _syncNow(SyncService sync) async {
    setState(() => _busy = true);
    await sync.syncNow(manual: true);
    if (!mounted) return;
    setState(() => _busy = false);
    if (sync.error != null) {
      if (!sync.accountMismatch) _toast(sync.error!);
      return;
    }
    _toast('同步完成');
  }

  Future<void> _rebind(SyncService sync) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('换绑门户账号'),
        content: const Text(
          '本机当前绑定的其他门户账号数据将被清除，包括 JavDB / Telegram / '
          'CF 登录凭证；随后会用当前账号重新同步。\n\n'
          '观影历史、收藏、订阅与偏好会保留。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('确认换绑'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    setState(() => _busy = true);
    try {
      await sync.rebind();
      if (!mounted) return;
      if (sync.error != null) {
        _toast(sync.error!);
      } else {
        await context.read<AuthProvider>().clearBackendCredentials();
        if (mounted) context.read<UserStateProvider>().reset();
        _toast('换绑完成，已重新同步');
      }
    } catch (e) {
      AppLogger.warning('Rebind failed: $e');
      if (mounted) _toast('换绑失败，请稍后重试');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _logout(SyncService sync) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('退出多端同步'),
        content: const Text('退出后本机将不再自动同步，本地数据不受影响。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('退出'),
          ),
        ],
      ),
    );
    if (confirmed != true) return;
    await sync.logout();
  }

  void _toast(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('多端同步')),
      body: Consumer<SyncService>(
        builder: (context, sync, _) {
          if (!sync.loaded) {
            return const Center(child: CircularProgressIndicator());
          }
          return ListView(
            padding: const EdgeInsets.symmetric(vertical: 8),
            children: sync.loggedIn
                ? _loggedIn(context, sync)
                : _loginForm(context, sync),
          );
        },
      ),
    );
  }

  List<Widget> _loginForm(BuildContext context, SyncService sync) {
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
        child: Text(
          '使用统一门户账号登录，观影历史、收藏、订阅、频道与偏好会在多台设备间同步。'
          '登录凭证仅保存在本机。',
          style: Theme.of(context).textTheme.bodySmall,
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
        child: TextField(
          controller: _baseCtrl,
          keyboardType: TextInputType.url,
          decoration: const InputDecoration(
            labelText: '门户地址',
            hintText: 'https://47.99.132.211',
            border: OutlineInputBorder(),
          ),
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
        child: TextField(
          controller: _userCtrl,
          autocorrect: false,
          decoration: const InputDecoration(
            labelText: '用户名',
            border: OutlineInputBorder(),
          ),
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
        child: TextField(
          controller: _passCtrl,
          obscureText: true,
          decoration: const InputDecoration(
            labelText: '密码',
            border: OutlineInputBorder(),
          ),
          onSubmitted: (_) => _busy ? null : _login(sync),
        ),
      ),
      if (sync.error != null)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
          child: Text(
            sync.error!,
            style: TextStyle(color: Theme.of(context).colorScheme.error),
          ),
        ),
      Padding(
        padding: const EdgeInsets.all(16),
        child: FilledButton(
          onPressed: _busy ? null : () => _login(sync),
          child: _busy
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Text('登录并同步'),
        ),
      ),
    ];
  }

  List<Widget> _loggedIn(BuildContext context, SyncService sync) {
    final theme = Theme.of(context);
    final uid = sync.uid;
    return [
      ListTile(
        leading: const Icon(Icons.account_circle_outlined),
        title: Text(sync.username.isEmpty ? '已登录' : sync.username),
        subtitle: Text(sync.portalBase),
      ),
      ListTile(
        leading: const Icon(Icons.fingerprint),
        title: const Text('账号标识'),
        subtitle: Text(uid.isEmpty ? '—' : uid),
      ),
      ListTile(
        leading: const Icon(Icons.schedule),
        title: const Text('上次同步'),
        subtitle: Text(_lastSyncText(sync.lastSyncAt)),
        trailing: _busy || sync.syncing
            ? const SizedBox(
                width: 20,
                height: 20,
                child: CircularProgressIndicator(strokeWidth: 2),
              )
            : TextButton(
                onPressed: () => _syncNow(sync),
                child: const Text('立即同步'),
              ),
      ),
      SwitchListTile(
        secondary: const Icon(Icons.sync),
        title: const Text('自动同步'),
        subtitle: const Text('启动与回到前台时自动同步（60 秒内不重复）'),
        value: sync.autoSync,
        onChanged: _busy ? null : sync.setAutoSync,
      ),
      SwitchListTile(
        secondary: const Icon(Icons.lock_outline),
        title: const Text('同步登录凭证'),
        subtitle:
            const Text('加密上传 JavDB / Telegram / CF 登录态，换设备免重复登录；关闭后仅同步公开数据'),
        value: sync.syncCredentials,
        onChanged: _busy ? null : sync.setSyncCredentials,
      ),
      const Padding(
        padding: EdgeInsets.fromLTRB(72, 0, 16, 8),
        child: Text(
          '注意：同一 Telegram 会话在多端同时在线可能触发 AUTH_KEY_DUPLICATED 或掉线。',
          style: TextStyle(fontSize: 12),
        ),
      ),
      if (sync.error != null && !sync.accountMismatch)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
          child: Text(
            sync.error!,
            style: TextStyle(color: theme.colorScheme.error),
          ),
        ),
      if (sync.accountMismatch)
        Card(
          margin: const EdgeInsets.fromLTRB(16, 12, 16, 4),
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('需要换绑账号',
                    style: theme.textTheme.titleSmall
                        ?.copyWith(color: theme.colorScheme.error)),
                const SizedBox(height: 8),
                const Text(
                  '本机已绑定其他门户账号。换绑会清除本机的 JavDB / Telegram / '
                  'CF 登录凭证，再使用当前账号重新同步。',
                ),
                const SizedBox(height: 12),
                FilledButton(
                  onPressed: _busy ? null : () => _rebind(sync),
                  child: const Text('换绑并重新同步'),
                ),
              ],
            ),
          ),
        ),
      if (sync.warnings.isNotEmpty)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
          child: Text(
            sync.warnings.join('\n'),
            style: theme.textTheme.bodySmall
                ?.copyWith(color: theme.colorScheme.error),
          ),
        ),
      if (sync.telegramRestart)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
          child: Text(
            'Telegram 登录态已更新，正在重新连接',
            style: theme.textTheme.bodySmall,
          ),
        ),
      const Divider(height: 32),
      ListTile(
        leading: Icon(Icons.logout, color: theme.colorScheme.error),
        title: Text('退出多端同步', style: TextStyle(color: theme.colorScheme.error)),
        onTap: _busy ? null : () => _logout(sync),
      ),
    ];
  }

  static String _lastSyncText(int millis) {
    if (millis <= 0) return '尚未同步';
    final dt = DateTime.fromMillisecondsSinceEpoch(millis);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${dt.year}-${two(dt.month)}-${two(dt.day)} '
        '${two(dt.hour)}:${two(dt.minute)}';
  }
}
