import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';

/// 全屏图片查看器：黑底 PageView 翻页，双指缩放拖动查看细节。
/// resolveUrl 用于把相对地址补全为可加载的完整 URL。
class ImageViewerScreen extends StatefulWidget {
  final List<String> urls;
  final int initial;
  final String Function(String)? resolveUrl;

  const ImageViewerScreen({
    super.key,
    required this.urls,
    this.initial = 0,
    this.resolveUrl,
  });

  @override
  State<ImageViewerScreen> createState() => _ImageViewerScreenState();
}

class _ImageViewerScreenState extends State<ImageViewerScreen> {
  late int _page =
      widget.urls.isEmpty ? 0 : widget.initial.clamp(0, widget.urls.length - 1);

  String _resolve(String url) {
    final resolver = widget.resolveUrl;
    return resolver == null ? url : resolver(url);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: Colors.black,
      appBar: AppBar(
        backgroundColor: Colors.black,
        foregroundColor: Colors.white,
        title: Text('${_page + 1} / ${widget.urls.length}'),
      ),
      body: PageView.builder(
        itemCount: widget.urls.length,
        controller: PageController(initialPage: _page),
        onPageChanged: (i) => setState(() => _page = i),
        itemBuilder: (context, i) {
          return InteractiveViewer(
            maxScale: 5,
            child: Center(
              child: CachedNetworkImage(
                imageUrl: _resolve(widget.urls[i]),
                fit: BoxFit.contain,
                placeholder: (_, __) => const Center(
                    child: CircularProgressIndicator(strokeWidth: 2)),
                errorWidget: (_, __, ___) => const Icon(Icons.broken_image,
                    size: 80, color: Colors.white38),
              ),
            ),
          );
        },
      ),
    );
  }
}
