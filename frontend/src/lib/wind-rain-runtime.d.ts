export type RainEdge = { left: number; right: number; top: number }
export type RainEdges = RainEdge[] & { settingsOpen?: boolean; background?: 'live' | 'classic' }
export type RainRuntime = {
  setAmount(value: number): void
  setPaused(value: boolean): void
  setSplashes(value: boolean): void
  setEdges(edges: RainEdges): void
  dispose(): void
}
export function createWindRain(host: HTMLElement, report: (rain: number, fps?: number, splashes?: number) => void): RainRuntime
