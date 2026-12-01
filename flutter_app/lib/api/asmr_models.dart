/// ASMR 专区（asmr1.cc）模型：字段对应后端 /api/asmr/* 的 JSON envelope。
class AsmrCategory {
  final int id;
  final String name;
  final int count;

  AsmrCategory({required this.id, required this.name, this.count = 0});

  factory AsmrCategory.fromJson(Map<String, dynamic> json) {
    return AsmrCategory(
      id: json['id'] as int? ?? 0,
      name: json['name'] as String? ?? '',
      count: json['count'] as int? ?? 0,
    );
  }
}

class AsmrTag {
  final int id;
  final String name;
  final int count;

  AsmrTag({required this.id, required this.name, this.count = 0});

  factory AsmrTag.fromJson(Map<String, dynamic> json) {
    return AsmrTag(
      id: json['id'] as int? ?? 0,
      name: json['name'] as String? ?? '',
      count: json['count'] as int? ?? 0,
    );
  }
}

class AsmrArticle {
  final int id;
  final String title;
  final String url;
  final String slug;
  final String coverUrl;
  final String publishedAt;
  final String excerpt;
  final String category;
  final List<AsmrTag> tags;

  /// 数据源：asmr1（WordPress 文章）或 asmrgay（OpenList 文件条目）。
  final String source;

  /// asmrgay 条目的 OpenList 绝对路径。
  final String path;

  /// asmrgay 条目是否为目录。
  final bool isDir;

  /// asmrgay 条目是否可直接播放。
  final bool playable;

  /// asmrgay 条目的媒体形式（hls/mp4/audio）。
  final String format;

  /// 文件大小（字节），asmr1 文章为 0。
  final int size;

  AsmrArticle({
    required this.id,
    required this.title,
    this.url = '',
    this.slug = '',
    this.coverUrl = '',
    this.publishedAt = '',
    this.excerpt = '',
    this.category = '',
    this.tags = const [],
    this.source = 'asmr1',
    this.path = '',
    this.isDir = false,
    this.playable = false,
    this.format = '',
    this.size = 0,
  });

  factory AsmrArticle.fromJson(Map<String, dynamic> json) {
    return AsmrArticle(
      id: json['id'] as int? ?? 0,
      title: json['title'] as String? ?? '',
      url: json['url'] as String? ?? '',
      slug: json['slug'] as String? ?? '',
      coverUrl: json['cover_url'] as String? ?? '',
      publishedAt: json['published_at'] as String? ?? '',
      excerpt: json['excerpt'] as String? ?? '',
      category: json['category'] as String? ?? '',
      tags: (json['tags'] as List<dynamic>?)
              ?.map((e) => AsmrTag.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrTag>[],
      source: json['source'] as String? ?? 'asmr1',
      path: json['path'] as String? ?? '',
      isDir: json['is_dir'] as bool? ?? false,
      playable: json['playable'] as bool? ?? false,
      format: json['format'] as String? ?? '',
      size: (json['size'] as num?)?.toInt() ?? 0,
    );
  }
}

class AsmrFeedPage {
  final List<AsmrArticle> items;
  final int page;
  final int maxPage;
  final int total;
  final bool hasNext;
  final String message;

  AsmrFeedPage({
    required this.items,
    required this.page,
    required this.maxPage,
    required this.total,
    required this.hasNext,
    this.message = '',
  });

  factory AsmrFeedPage.fromJson(Map<String, dynamic> json) {
    return AsmrFeedPage(
      items: (json['items'] as List<dynamic>?)
              ?.map((e) => AsmrArticle.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrArticle>[],
      page: json['page'] as int? ?? 1,
      maxPage: json['max_page'] as int? ?? 0,
      total: json['total'] as int? ?? 0,
      hasNext: json['has_next'] as bool? ?? false,
      message: json['message'] as String? ?? '',
    );
  }
}

class AsmrTagPage {
  final List<AsmrTag> items;
  final int page;
  final int maxPage;
  final int total;
  final bool hasNext;

  AsmrTagPage({
    required this.items,
    required this.page,
    required this.maxPage,
    required this.total,
    required this.hasNext,
  });

  factory AsmrTagPage.fromJson(Map<String, dynamic> json) {
    return AsmrTagPage(
      items: (json['items'] as List<dynamic>?)
              ?.map((e) => AsmrTag.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrTag>[],
      page: json['page'] as int? ?? 1,
      maxPage: json['max_page'] as int? ?? 0,
      total: json['total'] as int? ?? 0,
      hasNext: json['has_next'] as bool? ?? false,
    );
  }
}

class AsmrHome {
  final List<AsmrCategory> categories;
  final List<AsmrTag> tags;

  AsmrHome({required this.categories, required this.tags});

  factory AsmrHome.fromJson(Map<String, dynamic> json) {
    return AsmrHome(
      categories: (json['categories'] as List<dynamic>?)
              ?.map((e) => AsmrCategory.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrCategory>[],
      tags: (json['tags'] as List<dynamic>?)
              ?.map((e) => AsmrTag.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrTag>[],
    );
  }
}

/// 已解析的播放源（站点仅开放最高清晰度）。
class AsmrStream {
  final String url;
  final String referer;
  final String label;
  final String format;
  final int size;
  final int height;

  /// true 表示客户端可直连（源站开放 CORS），无需本机中继代理。
  final bool direct;

  AsmrStream({
    required this.url,
    required this.referer,
    this.label = '',
    this.format = 'mp4',
    this.size = 0,
    this.height = 0,
    this.direct = false,
  });

  factory AsmrStream.fromJson(Map<String, dynamic> json) {
    return AsmrStream(
      url: json['url'] as String? ?? '',
      referer: json['referer'] as String? ?? '',
      label: json['label'] as String? ?? '',
      format: json['format'] as String? ?? 'mp4',
      size: json['size'] as int? ?? 0,
      height: json['height'] as int? ?? 0,
      direct: json['direct'] as bool? ?? false,
    );
  }
}

class AsmrArticleDetail {
  final AsmrArticle article;
  final String contentText;
  final List<AsmrStream> streams;
  final bool playable;
  final String message;

  AsmrArticleDetail({
    required this.article,
    this.contentText = '',
    this.streams = const [],
    this.playable = false,
    this.message = '',
  });

  factory AsmrArticleDetail.fromJson(Map<String, dynamic> json) {
    return AsmrArticleDetail(
      article: AsmrArticle.fromJson(
          (json['article'] as Map<String, dynamic>?) ?? const {}),
      contentText: json['content_text'] as String? ?? '',
      streams: (json['streams'] as List<dynamic>?)
              ?.map((e) => AsmrStream.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrStream>[],
      playable: json['playable'] as bool? ?? false,
      message: json['message'] as String? ?? '',
    );
  }
}

/// 聚合搜索中的单个数据源结果。
class AsmrSearchGroup {
  final String source;
  final String name;
  final List<AsmrArticle> items;
  final int total;
  final String error;

  AsmrSearchGroup({
    required this.source,
    required this.name,
    this.items = const [],
    this.total = 0,
    this.error = '',
  });

  factory AsmrSearchGroup.fromJson(Map<String, dynamic> json) {
    final source = json['source'] as String? ?? 'asmr1';
    return AsmrSearchGroup(
      source: source,
      name: json['name'] as String? ?? source,
      items: (json['items'] as List<dynamic>?)
              ?.map((e) {
                final map = (e as Map).cast<String, dynamic>();
                return AsmrArticle.fromJson({...map, 'source': map['source'] ?? source});
              })
              .toList() ??
          const <AsmrArticle>[],
      total: json['total'] as int? ?? 0,
      error: json['error'] as String? ?? '',
    );
  }
}

/// 双源聚合搜索结果（按源分组，单源失败只影响本组）。
class AsmrSearchResult {
  final String query;
  final List<AsmrSearchGroup> groups;

  AsmrSearchResult({required this.query, required this.groups});

  factory AsmrSearchResult.fromJson(Map<String, dynamic> json) {
    return AsmrSearchResult(
      query: json['query'] as String? ?? '',
      groups: (json['groups'] as List<dynamic>?)
              ?.map((e) => AsmrSearchGroup.fromJson(e as Map<String, dynamic>))
              .toList() ??
          const <AsmrSearchGroup>[],
    );
  }
}