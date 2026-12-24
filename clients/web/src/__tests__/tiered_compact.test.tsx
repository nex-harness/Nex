import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ModelMeta, ProviderRecord } from '../core/types';
import { useNexStore } from '../core/store';
import { ContextWindowsButton } from '../features/ContextPopover';
import { SettingsPage } from '../features/SettingsPage';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('Tiered pricing & auto-compact threshold display', () => {
  it('displays auto-compact marker, threshold summary, and tiered pricing hint in ContextPopover', () => {
    useNexStore.setState({ locale: 'en-US' });

    render(
      <ContextWindowsButton
        telemetry={{
          id: 't1',
          session_id: 's1',
          turn_idx: 1,
          runner_id: 'run1',
          provider_id: 'openai',
          model_id: 'gpt-5.4',
          trigger_source: 'user',
          context_window: 1050000,
          total_context_tokens: 230000,
          window_utilization_pct: 21.9,
          input_tokens: 200000,
          output_tokens: 2000,
          reasoning_tokens: 0,
          cache_read_tokens: 30000,
          cache_write_tokens: 0,
          cache_hit_rate_pct: 13.0,
          estimated_cost_usd: 0.5375,
          cache_saved_usd: 0.0675,
          breakdown: [],
          ttft_ms: 420,
          duration_ms: 1800,
          recorded_at: 1700000000000,
        }}
        contextLimit={1050000}
        autoCompactThresholdPct={24}
        pricing={{
          input_per_1m: 2.5,
          output_per_1m: 15,
          cache_read_per_1m: 0.25,
          cache_write_per_1m: 0,
          tiers: [
            {
              context_over_tokens: 272000,
              input_per_1m: 5,
              output_per_1m: 22.5,
              cache_read_per_1m: 0.5,
            },
          ],
        }}
      />,
    );

    const ringBtn = screen.getByTestId('context-ring-btn');
    expect(ringBtn.getAttribute('title')).toContain('Auto-compact: 24%');

    fireEvent.click(ringBtn);
    const marker = screen.getByTestId('context-compact-marker');
    expect(marker.style.left).toBe('24%');
    expect(screen.getByTestId('context-compact-threshold').textContent).toContain('Auto-compact: 24% (252.0K)');
    expect(screen.getByTestId('context-tiered-pricing-hint').textContent).toContain('>272.0K (2x)');
  });

  it('shows Compact badge for non-default threshold models and tiered pricing quick actions in Settings modal', () => {
    const provider: ProviderRecord = {
      id: 'openai',
      name: 'OpenAI',
      driver: 'openai_responses',
      base_url: 'https://api.openai.com/v1',
      api_key: 'sk-test',
      proxy_mode: 'direct',
      enabled: true,
    };
    const tieredModel: ModelMeta = {
      id: 'gpt-5.4',
      provider_id: 'openai',
      display_name: 'GPT-5.4',
      source: 'models.dev',
      context_window: 1050000,
      max_output_tokens: 128000,
      auto_compact_threshold_pct: 24,
      supports_vision: true,
      supports_pdf: true,
      supports_tools: true,
      supports_reasoning: true,
      supports_caching: true,
      pricing: {
        input_per_1m: 2.5,
        output_per_1m: 15,
        cache_read_per_1m: 0.25,
        cache_write_per_1m: 0,
        tiers: [
          {
            context_over_tokens: 272000,
            input_per_1m: 5,
            output_per_1m: 22.5,
            cache_read_per_1m: 0.5,
          },
        ],
      },
    };
    const flatModel: ModelMeta = {
      ...tieredModel,
      id: 'gpt-5.2',
      display_name: 'GPT-5.2',
      context_window: 400000,
      auto_compact_threshold_pct: 0,
      pricing: {
        input_per_1m: 1.75,
        output_per_1m: 14,
        cache_read_per_1m: 0.175,
        cache_write_per_1m: 0,
      },
    };

    try {
      useNexStore.setState({
        locale: 'en-US',
        mainView: 'settings',
        settingsSection: 'providers',
        providers: [provider],
        models: [tieredModel, flatModel],
      });

      render(<SettingsPage />);

      // Tiered model displays Compact 24% badge; default-80% model does not
      expect(screen.getByTestId('model-compact-badge-gpt-5.4').textContent).toBe('Compact 24%');
      expect(screen.queryByTestId('model-compact-badge-gpt-5.2')).toBeNull();

      // Open edit dialog for gpt-5.4
      fireEvent.click(screen.getByTestId('edit-model-gpt-5.4'));
      const input = screen.getByTestId('model-auto-compact-pct-input') as HTMLInputElement;
      expect(input.min).toBe('10');
      expect(input.value).toBe('24');

      // Tiered pricing notice shows 272K 2x and Reset 80% button
      const notice = screen.getByTestId('model-tiered-pricing-notice');
      expect(notice.textContent).toContain('2x');
      fireEvent.click(screen.getByTestId('model-reset-default-compact-btn'));
      expect(input.value).toBe('80');
      expect(screen.queryByTestId('model-reset-default-compact-btn')).toBeNull();

      // Once set to explicit 80%, "Use 24%" button appears and re-applies suggested threshold
      fireEvent.click(screen.getByTestId('model-apply-suggested-compact-btn'));
      expect(input.value).toBe('24');
    } finally {
      useNexStore.setState({
        mainView: 'workspace',
        providers: [],
        models: [],
      });
    }
  });

  it('renders compact ACP context ring and hides native-only auto-compact, breakdown, and trace rows', () => {
    useNexStore.setState({ locale: 'en-US' });

    const t1 = {
      id: 'acp_t1',
      session_id: 's_acp',
      turn_idx: 1,
      runner_id: 'run1',
      provider_id: 'acp:claude',
      model_id: 'default',
      trigger_source: 'chat',
      context_window: 200000,
      total_context_tokens: 42000,
      window_utilization_pct: 21.0,
      input_tokens: 8400,
      output_tokens: 1000,
      reasoning_tokens: 250,
      cache_read_tokens: 33600,
      cache_write_tokens: 0,
      cache_hit_rate_pct: 80.0,
      estimated_cost_usd: 0.012,
      cache_saved_usd: 0,
      breakdown: [],
      ttft_ms: 200,
      duration_ms: 1500,
      recorded_at: 1700000000,
    };
    const t2 = {
      ...t1,
      id: 'acp_t2',
      turn_idx: 2,
      total_context_tokens: 64000,
      window_utilization_pct: 32.0,
      input_tokens: 6400,
      output_tokens: 1500,
      reasoning_tokens: 0,
      cache_read_tokens: 57600,
      cache_hit_rate_pct: 90.0,
      estimated_cost_usd: 0.018,
      recorded_at: 1700000060,
    };

    render(
      <ContextWindowsButton
        isACP
        telemetry={t2}
        turnTelemetries={[t1, t2]}
        contextLimit={0}
      />,
    );

    const ringBtn = screen.getByTestId('context-ring-btn');
    expect(ringBtn.getAttribute('title')).toContain('64.0K / 200.0K (32%)');
    expect(ringBtn.getAttribute('title')).not.toContain('Auto-compact');

    fireEvent.click(ringBtn);

    const popover = screen.getByTestId('context-popover');
    expect(popover.textContent).toContain('64.0K/200.0K (32%)');
    expect(screen.queryByTestId('context-compact-marker')).toBeNull();
    expect(screen.queryByTestId('context-compact-threshold')).toBeNull();
    expect(screen.queryByTestId('context-cat-messages')).toBeNull();
    expect(screen.queryByTestId('open-trajectory-btn')).toBeNull();

    // Aggregated cost ($0.012 + $0.018 = $0.0300) and cache hit rate across turns
    const metricsBar = screen.getByTestId('context-acp-metrics-bar');
    expect(metricsBar.textContent).toContain('$0.0300');
    expect(metricsBar.textContent).toContain('86.0%');

    const summary = screen.getByTestId('context-acp-summary');
    expect(summary.textContent).toContain('Input tokens');
    expect(summary.textContent).toContain('Output tokens');
    expect(summary.textContent).toContain('Cache read');
    expect(summary.textContent).toContain('Reasoning tokens');
    expect(summary.textContent).toContain('Recorded turns');
  });
});
