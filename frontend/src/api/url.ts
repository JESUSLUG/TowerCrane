/**
 * Where the API is. The same origin by default: Vite (development) and nginx
 * (production, whose Content-Security-Policy only allows this origin) proxy
 * /api to the backend. VITE_API_URL overrides it at build time.
 */
export const API_URL: string = import.meta.env.VITE_API_URL || '/api/v1'
