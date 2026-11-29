/** Runs the Reality / ShadowTLS handshake-site check from the server (TLS 1.3 reachable?). */
export type RealityCheckFn = (host: string) => Promise<{ ok: boolean, ms: number, detail: string }>
