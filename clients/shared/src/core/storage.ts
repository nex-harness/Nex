/**
 * Platform-agnostic key-value storage adapter injected by Web (localStorage)
 * and Mobile (in-memory cache backed by expo-secure-store / AsyncStorage).
 */
export interface PlatformStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

const memoryFallback = new Map<string, string>();

const defaultWebStorage: PlatformStorage = {
  getItem(key: string): string | null {
    try {
      if (typeof localStorage !== 'undefined' && typeof localStorage.getItem === 'function') {
        return localStorage.getItem(key);
      }
    } catch {
      // ignore storage access errors
    }
    return memoryFallback.has(key) ? memoryFallback.get(key)! : null;
  },
  setItem(key: string, value: string): void {
    try {
      if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
        localStorage.setItem(key, value);
        return;
      }
    } catch {
      // ignore quota/access errors
    }
    memoryFallback.set(key, value);
  },
  removeItem(key: string): void {
    try {
      if (typeof localStorage !== 'undefined' && typeof localStorage.removeItem === 'function') {
        localStorage.removeItem(key);
        return;
      }
    } catch {
      // ignore access errors
    }
    memoryFallback.delete(key);
  },
};

let activeStorage: PlatformStorage = defaultWebStorage;

export function setPlatformStorage(storage: PlatformStorage): void {
  activeStorage = storage;
}

export function getPlatformStorage(): PlatformStorage {
  return activeStorage;
}

export function safeStorageGet(key: string): string | null {
  try {
    return activeStorage.getItem(key);
  } catch {
    return memoryFallback.has(key) ? memoryFallback.get(key)! : null;
  }
}

export function safeStorageSet(key: string, value: string): void {
  try {
    activeStorage.setItem(key, value);
  } catch {
    memoryFallback.set(key, value);
  }
}

export function safeStorageRemove(key: string): void {
  try {
    activeStorage.removeItem(key);
  } catch {
    memoryFallback.delete(key);
  }
}
