import React, { useState } from 'react';
import {
  ActivityIndicator,
  KeyboardAvoidingView,
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { CameraView, useCameraPermissions } from 'expo-camera';
import { ArrowRight, KeyRound, QrCode, Server, Trash2, X } from 'lucide-react-native';
import { parsePairingQR, useMobileStore } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

export default function ConnectScreen() {
  const colors = useTheme();
  const router = useRouter();
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const savedServers = useMobileStore((s) => s.savedServers);
  const connecting = useMobileStore((s) => s.connecting);
  const authEnabled = useMobileStore((s) => s.authEnabled);
  const authenticated = useMobileStore((s) => s.authenticated);
  const authError = useMobileStore((s) => s.authError);
  const connectToServer = useMobileStore((s) => s.connectToServer);
  const loginWithPassword = useMobileStore((s) => s.loginWithPassword);
  const removeSavedServer = useMobileStore((s) => s.removeSavedServer);

  const [urlInput, setUrlInput] = useState(serverUrl || 'https://nex.tylinux.cn');
  const [passwordInput, setPasswordInput] = useState('');
  const [needsPassword, setNeedsPassword] = useState(Boolean(serverUrl && authEnabled && !authenticated));
  const [scannerOpen, setScannerOpen] = useState(false);
  const [cameraPerm, requestCameraPerm] = useCameraPermissions();

  const handleConnect = async (overrideUrl?: string, opts?: { token?: string; name?: string }) => {
    const res = await connectToServer(overrideUrl ?? urlInput, opts);
    if (!res.ok) return;
    if (res.needsLogin) {
      setNeedsPassword(true);
      return;
    }
    router.replace('/chat');
  };

  const handleLogin = async () => {
    if (!passwordInput.trim()) return;
    const res = await loginWithPassword(passwordInput);
    if (res.ok) {
      setPasswordInput('');
      router.replace('/chat');
    }
  };

  const openScanner = async () => {
    if (!cameraPerm?.granted) {
      const granted = await requestCameraPerm();
      if (!granted.granted) return;
    }
    setScannerOpen(true);
  };

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <KeyboardAvoidingView
        style={styles.flex}
        behavior={Platform.OS === 'ios' ? 'padding' : undefined}
      >
        <ScrollView contentContainerStyle={styles.scroll} keyboardShouldPersistTaps="handled">
          <View style={styles.hero}>
            <View style={[styles.logoBadge, { backgroundColor: colors.primary }]}>
              <Text style={[styles.logoLetter, { color: colors.primaryForeground }]}>N</Text>
            </View>
            <Text style={[styles.title, { color: colors.foreground }]}>Nex</Text>
            <Text style={[styles.subtitle, { color: colors.foregroundSubtle }]}>
              Connect to your Nex Server to supervise runners, review diffs, and chat on the go.
            </Text>
          </View>

          <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
            <Text style={[styles.label, { color: colors.foregroundSubtle }]}>Server URL</Text>
            <View style={[styles.inputRow, { backgroundColor: colors.input, borderColor: colors.borderStrong }]}>
              <Server size={16} color={colors.foregroundSubtlest} />
              <TextInput
                value={urlInput}
                onChangeText={(t) => {
                  setUrlInput(t);
                  setNeedsPassword(false);
                }}
                placeholder="https://nex.example.com or http://192.168.1.10:8080"
                placeholderTextColor={colors.foregroundSubtlest}
                autoCapitalize="none"
                autoCorrect={false}
                keyboardType="url"
                style={[styles.input, { color: colors.foreground }]}
                testID="connect-url-input"
              />
            </View>

            {needsPassword && (
              <>
                <Text style={[styles.label, { color: colors.foregroundSubtle, marginTop: 10 }]}>
                  Server Password
                </Text>
                <View style={[styles.inputRow, { backgroundColor: colors.input, borderColor: colors.borderStrong }]}>
                  <KeyRound size={16} color={colors.foregroundSubtlest} />
                  <TextInput
                    value={passwordInput}
                    onChangeText={setPasswordInput}
                    placeholder="Enter server password"
                    placeholderTextColor={colors.foregroundSubtlest}
                    secureTextEntry
                    autoCapitalize="none"
                    style={[styles.input, { color: colors.foreground }]}
                    testID="connect-password-input"
                  />
                </View>
              </>
            )}

            {Boolean(authError) && (
              <Text style={[styles.errorText, { color: colors.destructive }]}>{authError}</Text>
            )}

            <View style={styles.btnRow}>
              <Pressable
                onPress={() => void (needsPassword ? handleLogin() : handleConnect())}
                disabled={connecting}
                style={[styles.primaryBtn, { backgroundColor: colors.primary }]}
                testID="connect-submit-btn"
              >
                {connecting ? (
                  <ActivityIndicator size="small" color={colors.primaryForeground} />
                ) : (
                  <>
                    <Text style={[styles.primaryBtnText, { color: colors.primaryForeground }]}>
                      {needsPassword ? 'Sign In' : 'Connect'}
                    </Text>
                    <ArrowRight size={16} color={colors.primaryForeground} />
                  </>
                )}
              </Pressable>

              <Pressable
                onPress={() => void openScanner()}
                style={[styles.qrBtn, { borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
                accessibilityLabel="Scan QR code"
              >
                <QrCode size={18} color={colors.foreground} />
              </Pressable>
            </View>
          </View>

          {savedServers.length > 0 && (
            <View style={styles.savedSection}>
              <Text style={[styles.sectionTitle, { color: colors.foregroundSubtlest }]}>
                RECENT SERVERS
              </Text>
              <View style={styles.savedList}>
                {savedServers.map((srv) => (
                  <Pressable
                    key={srv.id}
                    onPress={() => {
                      setUrlInput(srv.url);
                      void handleConnect(srv.url, { token: srv.token, name: srv.name });
                    }}
                    style={[styles.savedRow, { backgroundColor: colors.card, borderColor: colors.border }]}
                  >
                    <View style={styles.savedMeta}>
                      <Text style={[styles.savedName, { color: colors.foreground }]}>{srv.name}</Text>
                      <Text numberOfLines={1} style={[styles.savedUrl, { color: colors.foregroundSubtlest }]}>
                        {srv.url}
                      </Text>
                    </View>
                    <Pressable
                      onPress={() => removeSavedServer(srv.id)}
                      hitSlop={10}
                      style={styles.deleteBtn}
                    >
                      <Trash2 size={15} color={colors.foregroundSubtlest} />
                    </Pressable>
                  </Pressable>
                ))}
              </View>
            </View>
          )}
        </ScrollView>
      </KeyboardAvoidingView>

      <Modal visible={scannerOpen} animationType="slide" onRequestClose={() => setScannerOpen(false)}>
        <SafeAreaView style={[styles.safe, { backgroundColor: '#000' }]}>
          <View style={styles.scannerHeader}>
            <Text style={styles.scannerTitle}>Scan Pairing QR</Text>
            <Pressable onPress={() => setScannerOpen(false)} hitSlop={12}>
              <X size={22} color="#FFF" />
            </Pressable>
          </View>
          <CameraView
            style={styles.flex}
            barcodeScannerSettings={{ barcodeTypes: ['qr'] }}
            onBarcodeScanned={({ data }) => {
              const parsed = parsePairingQR(data);
              if (!parsed) return;
              setScannerOpen(false);
              setUrlInput(parsed.url);
              void handleConnect(parsed.url, { token: parsed.token, name: parsed.name });
            }}
          />
        </SafeAreaView>
      </Modal>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  flex: { flex: 1 },
  scroll: {
    padding: SPACING.xl,
    paddingTop: 48,
    gap: 24,
  },
  hero: {
    alignItems: 'center',
    gap: 10,
  },
  logoBadge: {
    width: 56,
    height: 56,
    borderRadius: 16,
    alignItems: 'center',
    justifyContent: 'center',
  },
  logoLetter: {
    fontSize: 28,
    fontWeight: '700',
  },
  title: {
    fontSize: 26,
    fontWeight: '700',
    letterSpacing: -0.4,
  },
  subtitle: {
    fontSize: 14,
    lineHeight: 20,
    textAlign: 'center',
    maxWidth: 320,
  },
  card: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.lg,
    gap: 8,
  },
  label: {
    fontSize: 12.5,
    fontWeight: '600',
  },
  inputRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 12,
    height: 44,
  },
  input: {
    flex: 1,
    fontSize: 14.5,
  },
  errorText: {
    fontSize: 12.5,
    marginTop: 4,
  },
  btnRow: {
    flexDirection: 'row',
    gap: 10,
    marginTop: 10,
  },
  primaryBtn: {
    flex: 1,
    height: 44,
    borderRadius: RADIUS.md,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
  },
  primaryBtnText: {
    fontSize: 15,
    fontWeight: '600',
  },
  qrBtn: {
    width: 44,
    height: 44,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  savedSection: {
    gap: 8,
  },
  sectionTitle: {
    fontSize: 11,
    fontWeight: '600',
    letterSpacing: 0.6,
  },
  savedList: {
    gap: 8,
  },
  savedRow: {
    flexDirection: 'row',
    alignItems: 'center',
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 14,
    paddingVertical: 12,
    gap: 10,
  },
  savedMeta: {
    flex: 1,
    minWidth: 0,
  },
  savedName: {
    fontSize: 14.5,
    fontWeight: '600',
  },
  savedUrl: {
    fontSize: 12,
    fontFamily: MONO_FONT,
    marginTop: 2,
  },
  deleteBtn: {
    padding: 4,
  },
  scannerHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
  },
  scannerTitle: {
    color: '#FFF',
    fontSize: 16,
    fontWeight: '600',
  },
});
