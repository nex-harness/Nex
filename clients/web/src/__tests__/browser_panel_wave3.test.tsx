import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useNexStore } from '../core/store';
import { wsClient } from '../core/wsClient';
import { BrowserTabPanel } from '../features/BrowserTabPanel';

describe('BrowserTabPanel Wave 3 & Wave 4 UI', () => {
  const rpcSpy = vi.fn();
  const sendSpy = vi.fn();

  beforeEach(() => {
    vi.restoreAllMocks();
    rpcSpy.mockReset();
    sendSpy.mockReset();

    vi.spyOn(wsClient, 'connected', 'get').mockReturnValue(true);
    vi.spyOn(wsClient, 'requestRPC').mockImplementation(rpcSpy);
    vi.spyOn(wsClient, 'sendEnvelope').mockImplementation(sendSpy);
    vi.spyOn(wsClient, 'onBrowserFrame').mockReturnValue(() => {});

    rpcSpy.mockImplementation(async (_type: string, payload: Record<string, unknown>) => ({
      payload: {
        session_id: String(payload.session_id || 'sess_w3'),
        runner_id: 'run_w3',
        active_tab_id: 'tab_1',
        human_control: true,
        tabs: [
          {
            tab_id: 'tab_1',
            url: 'http://localhost:3000',
            title: 'Local App',
            viewport: { width: 1280, height: 720 },
            active: true,
            can_go_back: true,
            can_go_forward: false,
            console_errors: 1,
            network_errors: 1,
            human_control: true,
          },
          {
            tab_id: 'tab_2',
            url: 'https://docs.example.com',
            title: 'Docs',
            viewport: { width: 1280, height: 720 },
            active: false,
            can_go_back: false,
            can_go_forward: false,
          },
        ],
        diagnostics: {
          tab_id: 'tab_1',
          console: [{ level: 'error', text: 'TypeError: boom', ts: 1 }],
          network: [{ url: 'http://localhost:3000/api/fail', method: 'POST', status: 500, ts: 2 }],
        },
      },
    }));

    useNexStore.setState({
      locale: 'en-US',
      wsConnected: true,
      activeSessionId: 'sess_w3',
      selectedRunnerId: 'run_w3',
      sessions: [
        {
          id: 'sess_w3',
          runner_id: 'run_w3',
          title: 'Main',
          depth: 0,
          workspace_path: '/tmp/ws',
          agent_profile_slug: '',
          model_id: 'test-model',
          provider_id: 'test-prov',
          permission_mode: 'interactive',
          status: 'active',
          latest_context_tokens: 0,
          context_window_limit: 200000,
          created_at: 1,
          updated_at: 1,
          last_active_at: 1,
        },
      ],
      browserStates: {
        sess_w3: {
          session_id: 'sess_w3',
          runner_id: 'run_w3',
          active_tab_id: 'tab_1',
          human_control: true,
          tabs: [
            {
              tab_id: 'tab_1',
              url: 'http://localhost:3000',
              title: 'Local App',
              viewport: { width: 1280, height: 720 },
              active: true,
              can_go_back: true,
              can_go_forward: false,
              console_errors: 1,
              network_errors: 1,
              human_control: true,
            },
            {
              tab_id: 'tab_2',
              url: 'https://docs.example.com',
              title: 'Docs',
              viewport: { width: 1280, height: 720 },
              active: false,
              can_go_back: false,
              can_go_forward: false,
            },
          ],
        },
      },
      browserErrors: {},
      computerProbes: {
        run_w3: {
          available: true,
          companion_ready: true,
          permissions: { screen_recording: true, accessibility: true },
        },
      },
      preferences: { ...useNexStore.getState().preferences, display_browser_webrtc: true },
    });
  });

  it('renders multi-tab strip, switches and closes tabs, opens resolution popover and diagnostics drawer, and sends IME text', async () => {
    render(<BrowserTabPanel />);

    // Multi-tab strip with both tabs
    expect(screen.getByTestId('browser-tab-strip')).toBeTruthy();
    expect(screen.getByTestId('browser-tab-tab_1')).toBeTruthy();
    expect(screen.getByTestId('browser-tab-tab_2')).toBeTruthy();

    // Forward button disabled when can_go_forward === false; Back button enabled
    expect((screen.getByTestId('browser-back-btn') as HTMLButtonElement).disabled).toBe(false);
    expect((screen.getByTestId('browser-forward-btn') as HTMLButtonElement).disabled).toBe(true);

    // Close second tab
    fireEvent.click(screen.getByTestId('browser-tab-close-tab_2'));
    await waitFor(() => {
      expect(rpcSpy).toHaveBeenCalledWith(
        'browser.control',
        expect.objectContaining({ action: 'close_tab', tab_id: 'tab_2' }),
        expect.anything(),
      );
    });

    // Open resolution popover and apply 1920x1080 preset
    fireEvent.click(screen.getByTestId('browser-viewport-toggle'));
    expect(screen.getByTestId('browser-viewport-popover')).toBeTruthy();
    fireEvent.click(screen.getByText('1920 × 1080'));
    await waitFor(() => {
      expect(rpcSpy).toHaveBeenCalledWith(
        'browser.control',
        expect.objectContaining({ action: 'set_viewport', width: 1920, height: 1080 }),
        expect.anything(),
      );
    });

    // Diagnostics drawer opens and fetches console/network entries
    fireEvent.click(screen.getByTestId('browser-diagnostics-btn'));
    expect(screen.getByTestId('browser-diagnostics-drawer')).toBeTruthy();
    await waitFor(() => {
      expect(screen.getByText('TypeError: boom')).toBeTruthy();
    });

    // IME / mobile text bar sends kind='text'
    const textInput = screen.getByTestId('browser-text-input') as HTMLInputElement;
    fireEvent.change(textInput, { target: { value: '测试输入' } });
    fireEvent.submit(textInput.closest('form')!);
    expect(sendSpy).toHaveBeenCalledWith(
      'browser.input',
      expect.objectContaining({ kind: 'text', text: '测试输入', tab_id: 'tab_1' }),
      expect.anything(),
    );

    // WebRTC transport toggle is visible when display_browser_webrtc & runner display probe are ready
    expect(screen.getByTestId('browser-transport-toggle')).toBeTruthy();
  });
});
