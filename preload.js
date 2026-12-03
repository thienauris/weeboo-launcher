const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('weeboo', {
  win: {
    minimize: () => ipcRenderer.invoke('win:minimize'),
    toggleMaximize: () => ipcRenderer.invoke('win:toggleMaximize'),
    close: () => ipcRenderer.invoke('win:close'),
    isMaximized: () => ipcRenderer.invoke('win:isMaximized'),
    onMaximized: (cb) => ipcRenderer.on('win:maximized', (_e, v) => cb(v)),
  },
  settings: {
    get: () => ipcRenderer.invoke('settings:get'),
    set: (key, value) => ipcRenderer.invoke('settings:set', key, value),
  },
  request: (opts) => ipcRenderer.invoke('api:request', opts),
  steamPrepare: () => ipcRenderer.invoke('steam:prepare'),
  steamLaunchLogin: (opts) => ipcRenderer.invoke('steam:launchLogin', opts),
  steamLaunchOwn: (opts) => ipcRenderer.invoke('steam:launchOwn', opts),
  wcs: {
    status: (o) => ipcRenderer.invoke('wcs:status', o),
    installed: (o) => ipcRenderer.invoke('wcs:installed', o),
    cloudApps: () => ipcRenderer.invoke('wcs:cloudApps'),
    versions: (o) => ipcRenderer.invoke('wcs:versions', o),
    backup: (o) => ipcRenderer.invoke('wcs:backup', o),
    restore: (o) => ipcRenderer.invoke('wcs:restore', o),
    deleteVersion: (o) => ipcRenderer.invoke('wcs:deleteVersion', o),
    deleteApp: (o) => ipcRenderer.invoke('wcs:deleteApp', o),
    shaderInfo: (o) => ipcRenderer.invoke('wcs:shaderInfo', o),
    shaderBackup: (o) => ipcRenderer.invoke('wcs:shaderBackup', o),
    shaderRestore: (o) => ipcRenderer.invoke('wcs:shaderRestore', o),
    onEvent: (cb) => ipcRenderer.on('wcs:event', (_e, ev) => cb(ev)),
  },
  info: () => ipcRenderer.invoke('app:info'),
  autostart: {
    set: (enabled) => ipcRenderer.invoke('autostart:set', enabled),
    get: () => ipcRenderer.invoke('autostart:get'),
  },
  notify: (title, body) => ipcRenderer.invoke('notify', { title, body }),
  hotkey: {
    register: (accelerator) => ipcRenderer.invoke('hotkey:register', accelerator),
    unregisterAll: () => ipcRenderer.invoke('hotkey:unregisterAll'),
    onHotkey: (cb) => ipcRenderer.on('hotkey:fired', (_e, accel) => cb(accel)),
  },
  openExternal: (url) => ipcRenderer.invoke('shell:openExternal', url),
  openPaymentWindow: (url) => ipcRenderer.invoke('pay:openWindow', url),
});
