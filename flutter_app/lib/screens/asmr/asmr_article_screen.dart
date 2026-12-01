import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../../api/asmr_models.dart';
import '../../api/client.dart';
import '../../api/models.dart';
import '../../services/backend_launcher.dart';
import '../../services/image_url.dart';
import '../../services/logger.dart';
import '../../widgets/common_ui.dart';
import '../hls_player.dart';
import '../video_player_screen.dart';

/// 打开 ASMR 文章详情。
void pushAsmrArticle(
    BuildContext context, AsmrArticle article, JavDBClient client) {
  Navigator.push(
    context,
    MaterialPageRoute(
      builder: (_) => AsmrArticleScreen(client: client, article: article),
    ),
  );
}

/// ASMR 文章详情：封面/标题/标签 + 播放（abyssplayer 解析出的 MP4 直链，
/// 经本机 /api/hls/segment 中继补齐 Referer 与 Range）；音频类内容无播放源。
class AsmrArticleScreen extends StatefulWidget {
  final JavDBClient client;
  final AsmrArticle article;

  const AsmrArticleScreen({
    super.key,
    required this.client,
    required this.article,
  });

  @override
  State<AsmrArticleScreen> createState() => _AsmrArticleScreenState();
}

class _AsmrArticleScreenState extends State<AsmrArticleScreen> {
  AsmrArticleDetail? _detail;
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final detail = widget.article.source == 'asmrgay'
          ? await widget.client.asmrGayArticle(widget.article.path)
          : await widget.client.asmrArticle(id: widget.article.id);
      if (!mounted) return;
      setState(() {
        _detail = detail;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
      AppLogger.error('Failed to load asmr article', e);
    }
  }

  /// Web 端由 HlsPlayerScreen 自行包装代理（url 传上游 + referer）；
  /// 原生端在此包装为本机中继（ExoPlayer 直接请求中继并按 Range 拉流）；
  /// 源站开放 CORS（direct=true）时两端都直连。
  String _playerUrl(AsmrStream stream) {
    if (stream.direct || kIsWeb) return stream.url;
    final query = Uri(queryParameters: {
      'u': stream.url,
      if (stream.referer.isNotEmpty) 'ref': stream.referer,
    }).query;
    return '${BackendLauncher.baseUrl}/api/hls/segment?$query';
  }

  void _play(AsmrArticleDetail detail) {
    if (detail.streams.isEmpty) return;
    final stream = detail.streams.first;
    final video = VideoStream(
      url: _playerUrl(stream),
      referer: kIsWeb ? stream.referer : null,
      format: stream.format.isNotEmpty ? stream.format : 'mp4',
      resolution: stream.label,
      qualityHeight: stream.height > 0 ? stream.height : null,
      source: widget.article.source,
      direct: stream.direct,
    );
    final Widget screen = kIsWeb
        ? HlsPlayerScreen(streams: [video], title: detail.article.title)
        : VideoPlayerScreen(
            streams: [video],
            title: detail.article.title,
            cover: detail.article.coverUrl,
          );
    Navigator.push(context, MaterialPageRoute(builder: (_) => screen));
  }

  @override
  Widget build(BuildContext context) {
    final detail = _detail;
    final article = detail?.article ?? widget.article;
    return Scaffold(
      appBar: AppBar(
        title: Text(
          article.title.isNotEmpty ? article.title : 'ASMR',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: const TextStyle(fontSize: 16),
        ),
        actions: [
          IconButton(
            tooltip: '重新解析',
            icon: const Icon(Icons.refresh),
            onPressed: _loading ? null : _load,
          ),
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
              ? ErrorRetryView(error: _error!, onRetry: _load)
              : ListView(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
                  children: [
                    _cover(context, article),
                    const SizedBox(height: 14),
                    Text(
                      article.title,
                      style: const TextStyle(
                          fontSize: 18, fontWeight: FontWeight.w700),
                    ),
                    const SizedBox(height: 8),
                    _meta(context, article),
                    if (article.tags.isNotEmpty) ...[
                      const SizedBox(height: 10),
                      Wrap(
                        spacing: 8,
                        runSpacing: 6,
                        children: [
                          for (final tag in article.tags)
                            Chip(
                              label: Text(tag.name,
                                  style: const TextStyle(fontSize: 12)),
                              visualDensity: VisualDensity.compact,
                              materialTapTargetSize:
                                  MaterialTapTargetSize.shrinkWrap,
                            ),
                        ],
                      ),
                    ],
                    const SizedBox(height: 16),
                    if (detail == null)
                      const SizedBox.shrink()
                    else if (detail.playable)
                      FilledButton.icon(
                        onPressed: () => _play(detail),
                        icon: const Icon(Icons.play_arrow),
                        label: Text(
                            '播放${detail.streams.first.label.isNotEmpty ? "（${detail.streams.first.label}）" : ""}'),
                      )
                    else
                      _notice(context, detail.message),
                    if ((detail?.contentText ?? '').isNotEmpty) ...[
                      const SizedBox(height: 16),
                      Text(
                        detail!.contentText,
                        style: TextStyle(
                            fontSize: 13,
                            height: 1.6,
                            color: Theme.of(context).hintColor),
                      ),
                    ],
                  ],
                ),
    );
  }

  Widget _cover(BuildContext context, AsmrArticle article) {
    final cover = article.coverUrl;
    return ClipRRect(
      borderRadius: BorderRadius.circular(14),
      child: AspectRatio(
        aspectRatio: 16 / 9,
        child: cover.isNotEmpty
            ? CachedNetworkImage(
                imageUrl: resolveImageUrl(cover),
                fit: BoxFit.cover,
                memCacheWidth: 1200,
                placeholder: (_, __) =>
                    Container(color: Theme.of(context).dividerColor),
                errorWidget: (_, __, ___) => Container(
                  color: Theme.of(context).dividerColor,
                  child: const Icon(Icons.image_outlined, size: 42),
                ),
              )
            : Container(
                color: Theme.of(context).dividerColor,
                child: const Icon(Icons.image_outlined, size: 42),
              ),
      ),
    );
  }

  Widget _meta(BuildContext context, AsmrArticle article) {
    final date = article.publishedAt.split('T').first;
    final parts = [
      if (article.category.isNotEmpty) article.category,
      if (date.isNotEmpty) date,
    ];
    if (parts.isEmpty) return const SizedBox.shrink();
    return Text(
      parts.join('  ·  '),
      style: TextStyle(fontSize: 12, color: Theme.of(context).hintColor),
    );
  }

  Widget _notice(BuildContext context, String message) {
    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: Theme.of(context).colorScheme.surfaceContainerHighest,
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.info_outline,
              size: 20, color: Theme.of(context).colorScheme.primary),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              message.isNotEmpty ? message : '该内容暂无内嵌播放源',
              style: TextStyle(
                  fontSize: 13, height: 1.4, color: Theme.of(context).hintColor),
            ),
          ),
        ],
      ),
    );
  }
}