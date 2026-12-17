export const MOCK = import.meta.env.VITE_MOCK === 'true';
export const IPFS_GATEWAY: string = import.meta.env.VITE_IPFS_GATEWAY ?? 'http://ipfs.lgtm.local';
export const GRAFANA_URL: string = import.meta.env.VITE_GRAFANA_URL ?? 'http://grafana.lgtm.local';

// Mirrors the limits the backend enforces (subject: 5s, 10MB, 10kB).
export const LIMITS = { timeSec: 5, memoryMb: 10, pythonMemoryMb: 128, outputKb: 10 };
