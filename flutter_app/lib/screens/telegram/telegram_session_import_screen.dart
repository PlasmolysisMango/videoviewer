import 'dart:convert';
import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../api/client.dart';
import '../../services/backend_launcher.dart';

/// 导入桌面端登录产生的 session.json，免验证码在安卓上继续使用同一会话。
class TelegramSessionImportScreen extends StatefulWidget {
  const TelegramSessionImportScreen({super.key});

  @override
  State<TelegramSessionImportScreen> createState() =>
      _TelegramSessionImportScreenState();
}

class _TelegramSessionImportScreenState
    extends State<TelegramSessionImportScreen> {
  static const _maxSessionBytes = 256 << 10;

  late final JavDBClient _client = JavDBClient(BackendLauncher.baseUrl);

  final _apiId = TextEditingController();
  final _apiHash = TextEditingController();
  final _phone = TextEditingController();
  final _bot = TextEditingController();

  Uint8List? _session;
  String _fileName = '';
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _apiId.dispose();
    _apiHash.dispose();
    _phone.dispose();
    _bot.dispose();
    super.dispose();
  }

  Future<void> _pickFile() async {
    setState(() => _error = null);
    try {
      final picked = await FilePicker.pickFiles(
        type: FileType.any,
        withData: true,
      );
      final file = picked?.files.single;
      final bytes = file?.bytes;
      if (file == null || bytes == null) return;
      if (bytes.isEmpty) {
        setState(() => _error = '文件为空');
        return;
      }
      if (bytes.length > _maxSessionBytes) {
        setState(() => _error = '文件过大，不是有效的 session 文件');
        return;
      }
      final bundle = _parseBundle(bytes);
      setState(() {
        _session = bundle?.session ?? bytes;
        _fileName = file.name;
        if (bundle != null) {
          if (bundle.apiId > 0) _apiId.text = '${bundle.apiId}';
          if (bundle.apiHash.isNotEmpty) _apiHash.text = bundle.apiHash;
          if (bundle.phone.isNotEmpty) _phone.text = bundle.phone;
          if (bundle.botUsername.isNotEmpty) _bot.text = bundle.botUsername;
        }
        _error = null;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = '选择文件失败: $e');
    }
  }

  /// 兼容两种输入：原始 session.json，或包含凭证的 JSON 包。
  _SessionBundle? _parseBundle(Uint8List bytes) {
    if (bytes.isEmpty || bytes.first != 0x7b) return null;
    try {
      final decoded = jsonDecode(utf8.decode(bytes));
      if (decoded is! Map<String, dynamic>) return null;
      final encoded =
          (decoded['session_base64'] ?? decoded['session']) as String?;
      if (encoded == null || encoded.isEmpty) return null;
      final raw = base64Decode(encoded);
      if (raw.isEmpty) return null;
      return _SessionBundle(
        session: raw,
        apiId: (decoded['api_id'] as num?)?.toInt() ?? 0,
        apiHash: decoded['api_hash'] as String? ?? '',
        phone: decoded['phone'] as String? ?? '',
        botUsername: decoded['bot_username'] as String? ?? '',
      );
    } catch (_) {
      return null;
    }
  }

  Future<void> _submit() async {
    final apiId = int.tryParse(_apiId.text.trim());
    final hash = _apiHash.text.trim();
    if (_session == null) {
      setState(() => _error = '请先选择 session.json 文件');
      return;
    }
    if (apiId == null || apiId <= 0) {
      setState(() => _error = '请输入有效的 api_id（数字）');
      return;
    }
    if (hash.isEmpty) {
      setState(() => _error = '请输入 api_hash');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final status = await _client.telegramImportSession(
        apiId: apiId,
        apiHash: hash,
        sessionBase64: base64Encode(_session!),
        phone: _phone.text.trim(),
        botUsername: _bot.text.trim(),
      );
      if (!mounted) return;
      if (status.loggedIn) {
        Navigator.pop(context, true);
        return;
      }
      setState(() {
        _busy = false;
        _error = status.error.isNotEmpty ? status.error : '导入后仍未登录';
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
      appBar: AppBar(title: const Text('导入会话')),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(20, 20, 20, 32),
        children: [
          _fileCard(context),
          const SizedBox(height: 20),
          TextFormField(
            controller: _apiId,
            keyboardType: TextInputType.number,
            inputFormatters: [FilteringTextInputFormatter.digitsOnly],
            decoration: const InputDecoration(
              labelText: 'api_id',
              hintText: '与桌面端登录时一致',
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
              labelText: '手机号（可选）',
              hintText: '+8613800138000',
              border: OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 14),
          TextFormField(
            controller: _bot,
            autocorrect: false,
            enableSuggestions: false,
            decoration: const InputDecoration(
              labelText: '极搜机器人用户名（可选）',
              hintText: 'jisou',
              prefixText: '@',
              border: OutlineInputBorder(),
            ),
          ),
          if (_error != null) ...[
            const SizedBox(height: 14),
            Text(
              _error!,
              style: TextStyle(
                  fontSize: 13, color: Theme.of(context).colorScheme.error),
            ),
          ],
          const SizedBox(height: 20),
          FilledButton(
            onPressed: _busy ? null : _submit,
            child: _busy
                ? const SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2))
                : const Text('导入并验证'),
          ),
          const SizedBox(height: 20),
          Text(
            '在电脑端登录后，从数据目录复制 telegram/session.json 传送到手机。'
            '该文件等同于登录凭证，请勿分享；导入后即替代本机原有会话。',
            style: TextStyle(fontSize: 12, color: Theme.of(context).hintColor),
          ),
        ],
      ),
    );
  }

  Widget _fileCard(BuildContext context) {
    final selected = _session != null;
    return Material(
      color: Theme.of(context).colorScheme.surfaceContainerHighest,
      borderRadius: BorderRadius.circular(12),
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: _busy ? null : _pickFile,
        child: Padding(
          padding: const EdgeInsets.all(16),
          child: Row(
            children: [
              Icon(selected ? Icons.description : Icons.upload_file,
                  color: selected
                      ? Theme.of(context).colorScheme.primary
                      : Theme.of(context).hintColor),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      selected ? _fileName : '选择 session.json',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      selected
                          ? '${_session!.length} 字节 · 点击重新选择'
                          : '从系统文件选择器导入',
                      style: TextStyle(
                          fontSize: 12, color: Theme.of(context).hintColor),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _SessionBundle {
  final Uint8List session;
  final int apiId;
  final String apiHash;
  final String phone;
  final String botUsername;

  _SessionBundle({
    required this.session,
    this.apiId = 0,
    this.apiHash = '',
    this.phone = '',
    this.botUsername = '',
  });
}
