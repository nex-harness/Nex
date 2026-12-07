import AsyncStorage from '@react-native-async-storage/async-storage';
import * as SecureStore from 'expo-secure-store';
import {
  setDefaultServerOrigin,
  setPlatformStorage,
  type PlatformStorage,
} from '@nex/shared';

const SECURE_KEYS = new Set(['nex.auth.token', 'nex.mobile.serverTokens']);
const PRELOAD_KEYS = [
  'nex.server.url',
  'nex.auth.token',
  'nex.mobile.servers',
  'nex.mobile.serverTokens',
  'nex.mobile.recentWorkspaces',
  'nex.mobile.locale',
  'nex.mobile.theme',
  'nex.mobile.expandThinking',
  'nex.mobile.selectedRunnerId',
  'nex.mobile.selectedWorkspacePath',
  'nex.mobile.selectedModel',
];

const cache = new Map<string, string>();
let hydrated = false;

function secureKeyName(key: string): string {
  // SecureStore keys must only contain alphanumeric, ".", "-", "_"
  return key.replace(/[^a-zA-Z0-9._-]/g, '_');
}

const nativeStorage: PlatformStorage = {
  getItem(key: string): string | null {
    return cache.has(key) ? cache.get(key)! : null;
  },
  setItem(key: string, value: string): void {
    cache.set(key, value);
    if (SECURE_KEYS.has(key)) {
      void SecureStore.setItemAsync(secureKeyName(key), value).catch(() => {
        void AsyncStorage.setItem(key, value).catch(() => {});
      });
    } else {
      void AsyncStorage.setItem(key, value).catch(() => {});
    }
  },
  removeItem(key: string): void {
    cache.delete(key);
    if (SECURE_KEYS.has(key)) {
      void SecureStore.deleteItemAsync(secureKeyName(key)).catch(() => {
        void AsyncStorage.removeItem(key).catch(() => {});
      });
    } else {
      void AsyncStorage.removeItem(key).catch(() => {});
    }
  },
};

setPlatformStorage(nativeStorage);
setDefaultServerOrigin('');

export async function hydrateNativeStorage(): Promise<void> {
  if (hydrated) return;
  await Promise.all(
    PRELOAD_KEYS.map(async (key) => {
      try {
        if (SECURE_KEYS.has(key)) {
          const val = await SecureStore.getItemAsync(secureKeyName(key));
          if (val !== null) {
            cache.set(key, val);
            return;
          }
        }
        const val = await AsyncStorage.getItem(key);
        if (val !== null) {
          cache.set(key, val);
        }
      } catch {
        // ignore storage read errors during bootstrap
      }
    }),
  );
  hydrated = true;
}

export function resetHydratedStorageForTests(): void {
  cache.clear();
  hydrated = false;
}
