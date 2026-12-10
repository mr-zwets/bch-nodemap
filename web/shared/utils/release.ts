/**
 * Release tagging: compare an advertised version with the newest official
 * release of its implementation (see server/utils/releases.ts).
 */

import { activeUpgrade, consensusStatus } from './consensus'

export interface Release {
  /** normalised version, e.g. "29.2.0" */
  version: string
  tag: string
  releasedAt: string | null
  url: string
}

/** implementation (as in parseUserAgent().impl) -> newest release */
export type ReleaseMap = Record<string, Release>

export type ReleaseTag = 'latest' | 'dev' | 'out-of-consensus' | null

/**
 * Software that does not implement the network upgrade active at `tip` (the
 * newest upgrade by default). Returns the reason, or null. Version only: an
 * old node keeps following the chain until the first block that uses the new
 * rules, so use isOutOfConsensus() to classify a node.
 */
export function outOfConsensus(impl: string, version: string, tip?: number | null): string | null {
  const up = activeUpgrade(tip)
  if (!up || !(impl in up.min) || !version || !parts(version).length) return null
  const min = up.min[impl]
  if (min === null) return `No ${impl} release implements the ${up.label} (${up.detail})`
  if (min !== undefined && compareVersions(version, min) < 0) return `${impl} ${version} does not implement the ${up.label} (${up.detail}); ${min} or later does`
  return null
}

/**
 * Out of consensus: runs software without the network upgrade active at the
 * snapshot's tip AND is not at the tip, i.e. it has (or is about to have)
 * rejected a block the network accepted. Such nodes are left out of the
 * counts by default. Needs reliable heights (crawler snapshots).
 */
export function isOutOfConsensus(impl: string, version: string, height: number | null | undefined, tip: number | null | undefined): boolean {
  if (height == null || tip == null) return false
  if (consensusStatus(height, tip) === 'at_tip') return false
  return outOfConsensus(impl, version, tip) !== null
}

/** "BCHunlimited2.1.0.0" / "v29.2.0" -> [2,1,0,0] / [29,2,0] */
function parts(v: string): number[] {
  const m = v.match(/\d+(\.\d+)*/)
  return m ? m[0].split('.').map(Number) : []
}

/** Numeric compare; missing trailing parts count as 0, so 2.1.0 == 2.1.0.0. */
export function compareVersions(a: string, b: string): number {
  const pa = parts(a)
  const pb = parts(b)
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (pa[i] ?? 0) - (pb[i] ?? 0)
    if (d !== 0) return Math.sign(d)
  }
  return 0
}

export function normaliseVersion(tag: string): string {
  return parts(tag).join('.')
}

/**
 * "out-of-consensus" when the version predates the current network upgrade
 * (takes precedence), "latest" when equal to the newest release, "dev" when
 * newer than it (unreleased build).
 */
export function releaseTag(impl: string, version: string, releases: ReleaseMap | null | undefined): ReleaseTag {
  if (outOfConsensus(impl, version)) return 'out-of-consensus'
  const rel = releases?.[impl]
  if (!rel || !version || !parts(version).length) return null
  const c = compareVersions(version, rel.version)
  return c === 0 ? 'latest' : c > 0 ? 'dev' : null
}
