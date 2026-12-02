import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../api/client.dart';
import '../../api/telegram_models.dart';
import '../../widgets/common_ui.dart';
import '../../widgets/image_viewer.dart';
import 'telegram_player.dart';

/// t.me 链接详情：帖子媒体 / 频道预览，可在 app 内播放或加入并订阅。
class TelegramLinkScreen extends StatefulWidget {
  final JavDBClient client;
  final String url;

  const TelegramLinkScreen({
    super.key,
    required this.client,
    required this.url,
  });

  @override
  State<TelegramLinkScreen> createState() => _TelegramLinkScreenState();
}

class _TelegramLinkScreenState extends State<TelegramLinkScreen> {
  TelegramLinkDetail? _detail;
  int _loadSeq = 0;
  bool _loading = true;
  bool _busy = false;
  bool _subscribed = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    final seq = ++_loadSeq;
    setState(() {
      _loading = _detail == null;
      _error = null;
    });
    try {
      final detail = await widget.client.telegramResolveLink(widget.url);
      var subscribed = false;
      if (detail.channel?.joined == true) {
        try {
          final subs = await widget.client.telegramSubscriptions();
          subscribed =
              subs.subscriptions.any((sub) => sub.id == detail.channel!.id);
        } catch (_) {}
      }
      if (!mounted || seq != _loadSeq) return;
      setState(() {
        _detail = detail;
        _subscribed = subscribed;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || seq != _loadSeq) return;
      if (_detail != null) {
        setState(() => _loading = false);
        _toast('刷新失败: $e');
        return;
      }
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  void _toast(String text) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  void _openMedia(TelegramMedia media) {
    if (media.kind == 'photo') {
      final path =
          media.streamUrl.isNotEmpty ? media.streamUrl : media.thumbUrl;
      if (path.isEmpty) return;
      Navigator.push(
        context,
        MaterialPageRoute(
          builder: (_) => ImageViewerScreen(
            urls: [path],
            resolveUrl: widget.client.telegramUrl,
          ),
        ),
      );
      return;
    }
    if (!media.playable) {
      _toast('该媒体暂不可播放');
      return;
    }
    openTelegramStream(
      context,
      client: widget.client,
      title: media.title.isNotEmpty ? media.title : media.fileName,
      streamUrl: media.streamUrl,
      mimeType: media.mimeType,
      fileName: media.fileName,
    );
  }

  Future<void> _subscribe(TelegramChannelInfo channel) async {
    setState(() => _busy = true);
    try {
      await widget.client.telegramSubscribe(
        channelId: channel.id,
        username: channel.username,
      );
      if (!mounted) return;
      setState(() => _subscribed = true);
      _toast('已订阅');
    } catch (e) {
      if (mounted) _toast('订阅失败: $e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _joinAndSubscribe(TelegramChannelInfo channel) async {
    final confirm = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('加入并订阅'),
        content: Text(
          '将用你的 Telegram 账号加入「${channel.displayName}」。'
          '加入会在账号中产生成员关系且不易撤销；最近提示加入频道有频率风险，'
          '本机默认限制 60 秒间隔、每日 10 个。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('确认加入'),
          ),
        ],
      ),
    );
    if (confirm != true || !mounted) return;

    setState(() => _busy = true);
    try {
      final result = await widget.client.telegramJoinChannel(
        channel.id,
        confirm: true,
        username: channel.username,
      );
      if (!mounted) return;
      setState(() {
        _subscribed = result.subscription != null;
        final detail = _detail;
        if (detail != null && detail.channel != null) {
          final info = result.channel ?? detail.channel!;
          _detail = TelegramLinkDetail(
            kind: detail.kind,
            url: detail.url,
            channel: info,
            post: detail.post,
            preview: detail.preview,
            previewError: detail.previewError,
            message: detail.message,
          );
        }
      });
      if (result.subscriptionError.isNotEmpty) {
        _toast('已加入频道，但订阅保存失败: ${result.subscriptionError}');
      } else {
        _toast('已加入并订阅');
      }
      await _load();
    } on TelegramApiException catch (e) {
      if (!mounted) return;
      final wait = e.retryAfterSeconds;
      _toast(wait > 0 ? '${e.message}（约 $wait 秒后重试）' : e.message);
    } catch (e) {
      if (mounted) _toast('加入失败: $e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final title = _detail?.channel?.displayName;
    return Scaffold(
      appBar: AppBar(
        title: Text(
          title != null && title.isNotEmpty ? title : 'Telegram 链接',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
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
    final detail = _detail;
    if (detail == null) return const SizedBox.shrink();
    if (detail.isPost) return _buildPost(context, detail);
    if (detail.isChannel) return _buildChannel(context, detail);
    return _buildUnsupported(context, detail);
  }

  Widget _buildPost(BuildContext context, TelegramLinkDetail detail) {
    final post = detail.post;
    final media = post?.media;
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      children: [
        if (detail.channel != null) _channelCard(context, detail.channel!),
        if (detail.channel != null &&
            !detail.channel!.joined &&
            detail.previewError.isNotEmpty) ...[
          const SizedBox(height: 12),
          _channelActions(context, detail.channel!),
        ],
        if (detail.previewError.isNotEmpty) ...[
          const SizedBox(height: 12),
          _noticeCard(context, detail.previewError),
        ],
        if (post != null) ...[
          const SizedBox(height: 12),
          if (post.caption.isNotEmpty)
            Container(
              decoration: cardDecoration(context),
              padding: const EdgeInsets.all(14),
              child: SelectableText(
                post.caption,
                style: const TextStyle(fontSize: 13.5, height: 1.5),
              ),
            ),
          if (media != null) ...[
            const SizedBox(height: 12),
            _mediaCard(context, media),
          ],
        ],
        if (post == null && detail.previewError.isEmpty)
          _noticeCard(context, '这条消息没有可展示的内容'),
      ],
    );
  }

  Widget _buildChannel(BuildContext context, TelegramLinkDetail detail) {
    final channel = detail.channel;
    if (channel == null) {
      return _noticeCard(context, '无法解析该频道');
    }
    final photos = detail.preview.where((m) => m.kind == 'photo').toList();
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      children: [
        _channelCard(context, channel),
        const SizedBox(height: 12),
        _channelActions(context, channel),
        const SizedBox(height: 16),
        Row(
          children: [
            const Text('最近媒体',
                style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700)),
            const Spacer(),
            if (detail.preview.isNotEmpty)
              Text('${detail.preview.length} 条',
                  style: TextStyle(
                      fontSize: 12, color: Theme.of(context).hintColor)),
          ],
        ),
        const SizedBox(height: 8),
        if (detail.previewError.isNotEmpty)
          _noticeCard(context, '${detail.previewError}\n加入频道后可浏览完整媒体。'),
        if (detail.previewError.isEmpty && detail.preview.isEmpty)
          _noticeCard(context, '频道暂无可预览的媒体'),
        if (detail.preview.isNotEmpty)
          GridView.builder(
            shrinkWrap: true,
            physics: const NeverScrollableScrollPhysics(),
            itemCount: detail.preview.length,
            gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
              crossAxisCount: 3,
              mainAxisSpacing: 6,
              crossAxisSpacing: 6,
              childAspectRatio: 0.78,
            ),
            itemBuilder: (context, index) {
              final media = detail.preview[index];
              return _previewTile(context, media, photos);
            },
          ),
      ],
    );
  }

  Widget _previewTile(
      BuildContext context, TelegramMedia media, List<TelegramMedia> photos) {
    final path = media.thumbUrl.isNotEmpty ? media.thumbUrl : media.streamUrl;
    return ClipRRect(
      borderRadius: BorderRadius.circular(8),
      child: Material(
        color: Theme.of(context).hintColor.withValues(alpha: 0.08),
        child: InkWell(
          onTap: () {
            if (media.kind == 'photo') {
              final urls = <String>[];
              var initial = 0;
              for (final item in photos) {
                final url =
                    item.streamUrl.isNotEmpty ? item.streamUrl : item.thumbUrl;
                if (url.isEmpty) continue;
                if (item.messageId == media.messageId) initial = urls.length;
                urls.add(url);
              }
              if (urls.isEmpty) return;
              Navigator.push(
                context,
                MaterialPageRoute(
                  builder: (_) => ImageViewerScreen(
                    urls: urls,
                    initial: initial,
                    resolveUrl: widget.client.telegramUrl,
                  ),
                ),
              );
              return;
            }
            _openMedia(media);
          },
          child: Stack(
            fit: StackFit.expand,
            children: [
              if (path.isEmpty)
                Icon(
                  media.kind == 'video'
                      ? Icons.movie_outlined
                      : Icons.audiotrack_rounded,
                  color: Theme.of(context).hintColor,
                )
              else
                CachedNetworkImage(
                  imageUrl: widget.client.telegramUrl(path),
                  fit: BoxFit.cover,
                  placeholder: (_, __) => const Center(
                    child: SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    ),
                  ),
                  errorWidget: (_, __, ___) => Icon(Icons.broken_image,
                      color: Theme.of(context).hintColor),
                ),
              if (media.kind != 'photo')
                Center(
                  child: Container(
                    padding: const EdgeInsets.all(6),
                    decoration: const BoxDecoration(
                      color: Colors.black45,
                      shape: BoxShape.circle,
                    ),
                    child: Icon(
                      media.kind == 'audio'
                          ? Icons.audiotrack_rounded
                          : Icons.play_arrow_rounded,
                      color: Colors.white,
                      size: 22,
                    ),
                  ),
                ),
              Positioned(
                left: 4,
                right: 4,
                bottom: 4,
                child: Text(
                  media.kind == 'photo'
                      ? '图片'
                      : (media.kind == 'audio'
                          ? '音频'
                          : (formatTelegramDuration(media.duration).isNotEmpty
                              ? formatTelegramDuration(media.duration)
                              : '视频')),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    color: Colors.white,
                    fontSize: 10,
                    shadows: [Shadow(color: Colors.black54, blurRadius: 4)],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _channelActions(BuildContext context, TelegramChannelInfo channel) {
    if (channel.joined) {
      return Row(
        children: [
          Expanded(
            child: FilledButton.icon(
              onPressed:
                  _busy || _subscribed ? null : () => _subscribe(channel),
              icon: Icon(_subscribed
                  ? Icons.check_circle_outline
                  : Icons.notifications_active_outlined),
              label: Text(_subscribed ? '已订阅' : '订阅'),
            ),
          ),
        ],
      );
    }
    return Row(
      children: [
        Expanded(
          child: FilledButton.icon(
            onPressed: _busy ? null : () => _joinAndSubscribe(channel),
            icon: _busy
                ? const SizedBox(
                    width: 16,
                    height: 16,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : const Icon(Icons.add_circle_outline),
            label: const Text('加入并订阅'),
          ),
        ),
      ],
    );
  }

  Widget _channelCard(BuildContext context, TelegramChannelInfo channel) {
    final hint = Theme.of(context).hintColor;
    final meta = <String>[
      if (channel.username.isNotEmpty) '@${channel.username}',
      if (channel.kindLabel.isNotEmpty) channel.kindLabel,
      if (channel.participants > 0) '${channel.participants} 成员',
      channel.joined ? '已加入' : '未加入',
    ].join('  ·  ');
    return Container(
      decoration: cardDecoration(context),
      padding: const EdgeInsets.all(14),
      child: Row(
        children: [
          CircleAvatar(
            radius: 22,
            backgroundColor:
                Theme.of(context).colorScheme.primary.withValues(alpha: 0.12),
            child: Icon(
              channel.kind == 'channel' ? Icons.podcasts : Icons.groups_rounded,
              color: Theme.of(context).colorScheme.primary,
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  channel.displayName,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                      fontSize: 15.5, fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 4),
                Text(
                  meta,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: hint),
                ),
              ],
            ),
          ),
          if (channel.joined)
            Icon(Icons.verified_outlined,
                size: 20, color: Theme.of(context).colorScheme.primary),
        ],
      ),
    );
  }

  Widget _mediaCard(BuildContext context, TelegramMedia media) {
    final hint = Theme.of(context).hintColor;
    final path = media.thumbUrl.isNotEmpty ? media.thumbUrl : media.streamUrl;
    final meta = <String>[
      switch (media.kind) {
        'video' => '视频',
        'audio' => '音频',
        'photo' => '图片',
        _ => media.kind,
      },
      if (formatTelegramSize(media.size).isNotEmpty)
        formatTelegramSize(media.size),
      if (formatTelegramDuration(media.duration).isNotEmpty)
        formatTelegramDuration(media.duration),
    ].where((s) => s.isNotEmpty).join('  ·  ');
    return Material(
      color: cardColor(context),
      borderRadius: BorderRadius.circular(12),
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: () => _openMedia(media),
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              ClipRRect(
                borderRadius: BorderRadius.circular(8),
                child: SizedBox(
                  height: media.kind == 'audio' ? 96 : 200,
                  width: double.infinity,
                  child: path.isEmpty
                      ? Icon(Icons.movie_outlined, color: hint)
                      : CachedNetworkImage(
                          imageUrl: widget.client.telegramUrl(path),
                          fit: media.kind == 'photo'
                              ? BoxFit.contain
                              : BoxFit.cover,
                          placeholder: (_, __) =>
                              const Center(child: CircularProgressIndicator()),
                          errorWidget: (_, __, ___) =>
                              Icon(Icons.broken_image, color: hint),
                        ),
                ),
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Icon(
                    media.kind == 'photo'
                        ? Icons.open_in_full
                        : Icons.play_circle_fill_rounded,
                    color: Theme.of(context).colorScheme.primary,
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      media.title.isNotEmpty ? media.title : media.fileName,
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          fontSize: 13.5, fontWeight: FontWeight.w600),
                    ),
                  ),
                ],
              ),
              if (meta.isNotEmpty) ...[
                const SizedBox(height: 4),
                Text(meta, style: TextStyle(fontSize: 11.5, color: hint)),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _noticeCard(BuildContext context, String text) {
    return Container(
      decoration: cardDecoration(context),
      padding: const EdgeInsets.all(14),
      child: Text(
        text,
        style: TextStyle(fontSize: 13, color: Theme.of(context).hintColor),
      ),
    );
  }

  Widget _buildUnsupported(BuildContext context, TelegramLinkDetail detail) {
    final message = detail.message.isNotEmpty
        ? detail.message
        : '暂不支持直接打开该链接，可复制后在 Telegram 中打开。';
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      children: [
        _noticeCard(context, message),
        const SizedBox(height: 12),
        _noticeCard(context, detail.url),
        const SizedBox(height: 12),
        FilledButton.icon(
          onPressed: () {
            Clipboard.setData(ClipboardData(text: detail.url));
            _toast('链接已复制');
          },
          icon: const Icon(Icons.copy_rounded),
          label: const Text('复制链接'),
        ),
      ],
    );
  }
}
