// MyGo 页面预加载桥接脚本：为 HqHelper 前端提供与 Electron 完全兼容的全局 API
(() => {
  if (!window.mygo || window.electronAPI) return;

  const clientVersion = __HQHELPER_CLIENT_VERSION__;
  const migrationPayload = __HQHELPER_MIGRATION_DATA__;
  const clientPlatform = window.mygo.platform;

  const call = (method, ...args) => window.mygo.call(method, ...args);
  const safeCall = (method, ...args) => call(method, ...args).catch(() => {});

  // 首次启动时同步注入从旧版 Electron 客户端迁移来的 localStorage 与背景图数据
  const runElectronMigration = () => {
    if (!migrationPayload) return;
    const isAppOrigin =
      window.location.protocol === 'mygo:' ||
      window.location.hostname === 'mygo.localhost' ||
      window.location.hostname === 'localhost';
    if (!isAppOrigin) return;

    const markComplete = () => { safeCall('ElectronAPI.MarkMigrationComplete'); };

    try {
      if (!window.localStorage.getItem('__hqhelper_electron_migrated')) {
        const ls = migrationPayload.localStorage || {};
        for (const [key, value] of Object.entries(ls)) {
          try {
            window.localStorage.setItem(key, value);
          } catch {}
        }
        window.localStorage.setItem('__hqhelper_electron_migrated', '1');
      }
    } catch {}

    if (!migrationPayload.hasBackground) {
      markComplete();
      return;
    }

    try {
      if (window.localStorage.getItem('__hqhelper_electron_bg_migrated')) {
        markComplete();
        return;
      }
    } catch {}

    call('ElectronAPI.GetMigratedBackground')
      .then((bg) => {
        if (!bg || !bg.dataBase64 || typeof window.indexedDB === 'undefined') {
          return;
        }
        return new Promise((resolve) => {
          try {
            const binaryStr = window.atob(bg.dataBase64);
            const bytes = new Uint8Array(binaryStr.length);
            for (let i = 0; i < binaryStr.length; i++) {
              bytes[i] = binaryStr.charCodeAt(i);
            }
            const blob = new Blob([bytes], { type: bg.mimeType || 'image/png' });
            const req = window.indexedDB.open('backgroundDB', 1);
            req.onupgradeneeded = () => {
              const db = req.result;
              if (!db.objectStoreNames.contains('backgroundStore')) {
                db.createObjectStore('backgroundStore');
              }
            };
            req.onerror = () => resolve();
            req.onsuccess = () => {
              const db = req.result;
              try {
                const tx = db.transaction('backgroundStore', 'readwrite');
                const store = tx.objectStore('backgroundStore');
                const getReq = store.get('appBackground');
                getReq.onsuccess = () => {
                  if (!getReq.result) {
                    store.put(blob, 'appBackground');
                  }
                };
                tx.oncomplete = () => {
                  try { window.localStorage.setItem('__hqhelper_electron_bg_migrated', '1'); } catch {}
                  db.close();
                  resolve();
                };
                tx.onerror = () => { db.close(); resolve(); };
                tx.onabort = () => { db.close(); resolve(); };
              } catch {
                db.close();
                resolve();
              }
            };
          } catch {
            resolve();
          }
        });
      })
      .catch(() => {})
      .finally(markComplete);
  };

  runElectronMigration();

  // 注入 Windows 自定义标题栏拖拽区域样式（由于前端 #drag-area 处于 z-index: -1，需在 header 上声明拖拽）
  const injectDragStyle = () => {
    if (clientPlatform !== 'win32') return;
    if (document.getElementById('mygo-titlebar-drag-style')) return;
    const style = document.createElement('style');
    style.id = 'mygo-titlebar-drag-style';
    style.textContent = `
      .env-electron:not(.env-overlay) #app-layout-header {
        --app-region: drag;
      }
      .env-electron:not(.env-overlay) #app-layout-header button,
      .env-electron:not(.env-overlay) #app-layout-header a,
      .env-electron:not(.env-overlay) #app-layout-header input,
      .env-electron:not(.env-overlay) #app-layout-header select,
      .env-electron:not(.env-overlay) #app-layout-header textarea,
      .env-electron:not(.env-overlay) #app-layout-header .app-info,
      .env-electron:not(.env-overlay) #app-layout-header .app-menu,
      .env-electron:not(.env-overlay) #app-layout-header .router-back-container,
      .env-electron:not(.env-overlay) #app-layout-header .n-button,
      .env-electron:not(.env-overlay) #app-layout-header .n-dropdown {
        --app-region: no-drag;
      }
    `;
    (document.head || document.documentElement).appendChild(style);
  };

  if (document.head || document.documentElement) {
    injectDragStyle();
  } else {
    document.addEventListener('DOMContentLoaded', injectDragStyle, { once: true });
  }

  // 兼容原 Electron preload.ts 暴露的 window.electronAPI
  Object.defineProperty(window, 'electronAPI', {
    value: Object.freeze({
      checkForUpdates: () => { safeCall('ElectronAPI.CheckForUpdates'); },
      installUpdate: () => { safeCall('ElectronAPI.InstallUpdate'); },
      onUpdateReady: (callback) => {
        if (typeof callback !== 'function') return;
        window.mygo.on('update-ready', (args) => {
          if (Array.isArray(args)) callback(...args);
          else callback(args);
        });
      },
      minimize: () => { window.mygo.window.minimize().catch(() => {}); },
      maximize: () => { window.mygo.window.toggleMaximize().catch(() => {}); },
      restore: () => { safeCall('ElectronAPI.WindowRestore'); },
      close: () => { window.mygo.window.close().catch(() => {}); },
      clientPlatform: Promise.resolve(clientPlatform),
      clientVersion: Promise.resolve(clientVersion),
      httpGet: (url, timeout) => call('ElectronAPI.HTTPGet', url, typeof timeout === 'number' ? timeout : 0),
      simulatePing: (domain) => call('ElectronAPI.SimulatePing', domain),
      downloadUpdatePack: (url) => call('ElectronAPI.DownloadUpdatePack', url),
      downloadAndOpen: (url, fileName) => call('ElectronAPI.DownloadAndOpen', url, fileName),
      prepareAutoUpdate: (req) => call('ElectronAPI.PrepareAutoUpdate', req),
      applyPendingUpdate: (relaunch) => call('ElectronAPI.ApplyPendingUpdate', relaunch !== false),
      onUpdateProgress: (callback) => {
        if (typeof callback !== 'function') return;
        window.mygo.on('update-progress', (progressData) => {
          callback(progressData);
        });
      },
      openUrlByBrowser: (url) => { safeCall('ElectronAPI.OpenUrlByBrowser', url); },
      copyText: (text) => call('ElectronAPI.CopyText', text),
      createNewWindow: (id, url, defaultWidth, defaultHeight, title) => {
        safeCall('ElectronAPI.CreateNewWindow', id, url, defaultWidth, defaultHeight, title);
      },
      toggleAlwaysOnTop: () => { safeCall('ElectronAPI.ToggleAlwaysOnTop'); },
      closeAllChildWindows: () => { safeCall('ElectronAPI.CloseAllChildWindows'); },
      updateTitleBarTheme: (isDarkMode) => { safeCall('ElectronAPI.UpdateTitleBarTheme', Boolean(isDarkMode)); },
      openDevTools: () => { safeCall('ElectronAPI.OpenDevTools'); },
      resetMainWindowBounds: () => { safeCall('ElectronAPI.ResetMainWindowBounds'); },
    }),
    enumerable: true,
  });

  // 兼容原 Electron preload.ts 暴露的 window.wsApi
  Object.defineProperty(window, 'wsApi', {
    value: Object.freeze({
      onMessage: (callback) => {
        if (typeof callback !== 'function') return () => {};
        return window.mygo.on('ws:message', (data) => callback(data));
      },
      onStatusChange: (callback) => {
        if (typeof callback !== 'function') return () => {};
        return window.mygo.on('ws:status', (status) => callback(status));
      },
      connect: (settings) => call('WsAPI.Connect', settings),
      disconnect: () => call('WsAPI.Disconnect'),
      testConnection: (settings) => call('WsAPI.TestConnection', settings),
    }),
    enumerable: true,
  });

  // 兼容原 Electron preload.ts 暴露的 window.$syncStore
  Object.defineProperty(window, '$syncStore', {
    value: Object.freeze({
      emit: (event, data) => {
        safeCall('ElectronAPI.StoreSync', event, data);
      },
      on: (event, callback) => {
        if (typeof callback !== 'function') return;
        window.mygo.on('store-sync', (payload) => {
          if (payload && payload.event === event) {
            callback(payload.data);
          }
        });
      },
    }),
    enumerable: true,
  });
})();
