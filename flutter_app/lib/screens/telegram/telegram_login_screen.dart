import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../services/backend_launcher.dart';

/// 分步登录：api_id/api_hash/手机号 → 验证码 →（可选）两步验证密码。
class TelegramLoginScreen extends StatefulWidget {
  const TelegramLoginScreen({super.key});

  @override
  State<TelegramLoginScreen> createState() => _TelegramLoginScreenState();
}

class _TelegramLoginScreenState extends State<TelegramLoginScreen> {
  late final JavDBClient _client = JavDBClient(BackendLauncher.baseUrl);

  final _apiId = TextEditingController();
  final _apiHash = TextEditingController();
  final _phone = TextEditingController();
  final _code = TextEditingController();
  final _password = TextEditingController();

  String _stage = 'start'; // start / code / password
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _apiId.dispose();
    _apiHash.dispose();
    _phone.dispose();
    _code.dispose();
    _password.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    final apiId = int.tryParse(_apiId.text.trim());
    final hash = _apiHash.text.trim();
    final phone = _phone.text.trim();
    if (apiId == null || apiId <= 0) {
      setState(() => _error = '请输入有效的 api_id（数字）');
      return;
    }
    if (hash.isEmpty) {
      setState(() => _error = '请输入 api_hash');
      return;
    }
    if (phone.isEmpty) {
      setState(() => _error = '请输入手机号（含国家区号，例如 +8613800138000）');
      return;
    }
    await _run(() => _client.telegramLoginStart(
          apiId: apiId,
          apiHash: hash,
          phone: phone,
        ));
  }

  Future<void> _submitCode() async {
    final code = _code.text.trim();
    if (code.isEmpty) {
      setState(() => _error = '请输入验证码');
      return;
    }
    await _run(() => _client.telegramLoginCode(code));
  }

  Future<void> _submitPassword() async {
    final password = _password.text;
    if (password.isEmpty) {
      setState(() => _error = '请输入两步验证密码');
      return;
    }
    await _run(() => _client.telegramLoginPassword(password));
  }

  Future<void> _run(Future<TelegramStatus> Function() action) async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final status = await action();
      if (!mounted) return;
      if (status.loggedIn) {
        Navigator.pop(context, true);
        return;
      }
      setState(() {
        _busy = false;
        if (status.stage == 'password_needed') {
          _stage = 'password';
        } else if (status.stage == 'code_sent') {
          _stage = 'code';
        } else if (status.error.isNotEmpty) {
          _error = status.error;
        }
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = e.toString().replaceFirst('Exception: ', '');
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('登录 Telegram')),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(20, 20, 20, 32),
        children: [
          _progress(context),
          const SizedBox(height: 20),
          switch (_stage) {
            'code' => _codeForm(context),
            'password' => _passwordForm(context),
            _ => _startForm(context),
          },
          if (_error != null) ...[
            const SizedBox(height: 14),
            Text(
              _error!,
              style: TextStyle(
                  fontSize: 13, color: Theme.of(context).colorScheme.error),
            ),
          ],
          const SizedBox(height: 20),
          Text(
            'api_id / api_hash 可在 my.telegram.org 创建应用后获取。'
            '登录信息仅保存在本机，用于建立 MTProto 连接。',
            style: TextStyle(fontSize: 12, color: Theme.of(context).hintColor),
          ),
        ],
      ),
    );
  }

  Widget _progress(BuildContext context) {
    final index = switch (_stage) {
      'code' => 1,
      'password' => 2,
      _ => 0,
    };
    return Row(
      children: [
        for (var i = 0; i < 3; i++) ...[
          Expanded(
            child: Container(
              height: 4,
              decoration: BoxDecoration(
                color: i <= index
                    ? Theme.of(context).colorScheme.primary
                    : Theme.of(context).dividerColor,
                borderRadius: BorderRadius.circular(2),
              ),
            ),
          ),
          if (i < 2) const SizedBox(width: 6),
        ],
      ],
    );
  }

  Widget _startForm(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        TextFormField(
          controller: _apiId,
          keyboardType: TextInputType.number,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          decoration: const InputDecoration(
            labelText: 'api_id',
            hintText: '12345678',
            border: OutlineInputBorder(),
          ),
        ),
        const SizedBox(height: 14),
        TextFormField(
          controller: _apiHash,
          autocorrect: false,
          enableSuggestions: false,
          decoration: const InputDecoration(
            labelText: 'api_hash',
            hintText: '32 位十六进制字符串',
            border: OutlineInputBorder(),
          ),
        ),
        const SizedBox(height: 14),
        TextFormField(
          controller: _phone,
          keyboardType: TextInputType.phone,
          decoration: const InputDecoration(
            labelText: '手机号',
            hintText: '+8613800138000',
            border: OutlineInputBorder(),
          ),
        ),
        const SizedBox(height: 20),
        FilledButton(
          onPressed: _busy ? null : _start,
          child: _busy
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2))
              : const Text('发送验证码'),
        ),
      ],
    );
  }

  Widget _codeForm(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text('验证码已通过 Telegram 发送到 ${_phone.text.trim()}',
            style: TextStyle(fontSize: 13, color: Theme.of(context).hintColor)),
        const SizedBox(height: 14),
        TextField(
          controller: _code,
          autofocus: true,
          keyboardType: TextInputType.number,
          inputFormatters: [FilteringTextInputFormatter.digitsOnly],
          decoration: const InputDecoration(
            labelText: '验证码',
            border: OutlineInputBorder(),
          ),
          onSubmitted: (_) {
            if (!_busy) _submitCode();
          },
        ),
        const SizedBox(height: 20),
        FilledButton(
          onPressed: _busy ? null : _submitCode,
          child: _busy
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2))
              : const Text('下一步'),
        ),
        TextButton(
          onPressed: _busy ? null : () => setState(() => _stage = 'start'),
          child: const Text('返回修改手机号'),
        ),
      ],
    );
  }

  Widget _passwordForm(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text('该账号启用了两步验证，请输入密码。',
            style: TextStyle(fontSize: 13, color: Theme.of(context).hintColor)),
        const SizedBox(height: 14),
        TextField(
          controller: _password,
          autofocus: true,
          obscureText: true,
          decoration: const InputDecoration(
            labelText: '两步验证密码',
            border: OutlineInputBorder(),
          ),
          onSubmitted: (_) {
            if (!_busy) _submitPassword();
          },
        ),
        const SizedBox(height: 20),
        FilledButton(
          onPressed: _busy ? null : _submitPassword,
          child: _busy
              ? const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2))
              : const Text('登录'),
        ),
      ],
    );
  }
}
