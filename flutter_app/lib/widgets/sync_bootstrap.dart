import 'dart:async';

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../providers/auth_provider.dart';
import '../providers/subscription_provider.dart';
import '../providers/theme_provider.dart';
import '../providers/user_state_provider.dart';
import '../services/subtitle_service.dart';
import '../services/subtitle_sync_service.dart';
import '../services/sync_service.dart';

/// Wires sync callbacks and triggers throttled auto-sync on start/resume.
class SyncBootstrap extends StatefulWidget {
  final Widget child;

  const SyncBootstrap({super.key, required this.child});

  @override
  State<SyncBootstrap> createState() => _SyncBootstrapState();
}

class _SyncBootstrapState extends State<SyncBootstrap>
    with WidgetsBindingObserver {
  bool _bound = false;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    WidgetsBinding.instance.addPostFrameCallback((_) => _bind());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && mounted) {
      unawaited(context.read<SyncService>().autoSyncNow());
    }
  }

  Future<void> _bind() async {
    if (!mounted || _bound) return;
    final sync = context.read<SyncService>();
    await sync.load();
    if (!mounted) return;
    sync.onApplied = _refreshProviders;
    _bound = true;
    unawaited(sync.autoSyncNow());
  }

  Future<void> _refreshProviders() async {
    if (!mounted) return;
    await Future.wait([
      context.read<ThemeProvider>().load(),
      SubtitleService.instance.loadSettings(),
      SubtitleSyncService.instance.load(),
      context.read<SubscriptionProvider>().load(),
      context.read<UserStateProvider>().reloadPrefs(),
      context.read<AuthProvider>().refreshBackendStatus(),
    ]);
  }

  @override
  Widget build(BuildContext context) => widget.child;
}