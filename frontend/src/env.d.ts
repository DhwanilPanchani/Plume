/// <reference types="vite/client" />
// Build-time variables for the hosted build only (see src/lib/config.ts). Unset locally.
interface ImportMetaEnv {
  readonly VITE_API_BASE_URL?: string
  /** PUBLIC: compiled into the bundle. Demo tenant key only. */
  readonly VITE_DEMO_API_KEY?: string
}
