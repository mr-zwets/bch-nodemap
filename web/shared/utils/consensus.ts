/**
 * Consensus / sync status of a node relative to the snapshot's tip.
 *
 * `height` is the start_height from the version message, i.e. the node's best
 * height when we connected, so 0-1 blocks of lag is normal.
 *
 *  - at_tip   within 2 blocks of the tip (or up to 6 ahead: a block found mid-crawl)
 *  - behind   3-144 blocks behind (≈ up to a day): syncing or just restarted
 *  - stalled  more than 144 blocks behind: almost certainly stuck or off consensus
 *  - unknown  no height reported, or far ahead of the tip (another chain)
 */
export type ConsensusStatus = 'at_tip' | 'behind' | 'stalled' | 'unknown'

export const CONSENSUS_STATUSES: ConsensusStatus[] = ['at_tip', 'behind', 'stalled', 'unknown']

export const AT_TIP_MAX_LAG = 2
export const BEHIND_MAX_LAG = 144
export const AHEAD_TOLERANCE = 6
/** The tip is the highest height reported by at least this many nodes. */
export const TIP_MIN_NODES = 3

export function consensusStatus(height: number | null | undefined, tip: number | null | undefined): ConsensusStatus {
  if (height == null || tip == null) return 'unknown'
  const lag = tip - height
  if (lag < -AHEAD_TOLERANCE) return 'unknown'
  if (lag <= AT_TIP_MAX_LAG) return 'at_tip'
  if (lag <= BEHIND_MAX_LAG) return 'behind'
  return 'stalled'
}

export const CONSENSUS_LABEL: Record<ConsensusStatus, string> = {
  at_tip: 'At tip',
  behind: 'Behind',
  stalled: 'Stalled',
  unknown: 'Unknown',
}

/**
 * BCH mainnet network upgrades: the last block before the new rules
 * (Bitcoin Cash Node's -upgradeNactivationheight defaults; 2022 from MTP).
 * Nodes that don't implement an upgrade stall at or shortly after it.
 *
 * `min`: per implementation, the oldest version that implements the upgrade
 * (null: no release does). Implementations not listed are never classed as
 * out of consensus. Add a row here when a network upgrade activates.
 */
export interface NetworkUpgrade {
  height: number
  label: string
  detail: string
  min: Record<string, string | null>
}
export const NETWORK_UPGRADES: NetworkUpgrade[] = [
  { height: 740237, label: 'May 2022 upgrade', detail: 'Native introspection, bigger script integers', min: { 'Bitcoin Cash Node': '24.0.0' } },
  { height: 792772, label: 'May 2023 upgrade', detail: 'CashTokens, P2SH32', min: { 'Bitcoin Cash Node': '25.0.0' } },
  { height: 845890, label: 'May 2024 upgrade', detail: 'Adaptive block size limit (ABLA)', min: { 'Bitcoin Cash Node': '27.0.0' } },
  {
    height: 898373,
    label: 'May 2025 upgrade',
    detail: 'VM limits, BigInt',
    // no BCH Unlimited release implements 2025 or 2026 (latest is 2.1.0.0, May 2024)
    min: { 'Bitcoin Cash Node': '28.0.0', 'BCH Unlimited': null },
  },
  {
    height: 951144,
    label: 'May 2026 upgrade',
    detail: 'Bitops, loops, functions, P2S',
    // First release v29.0.0. 28.0.2 is the unreleased master version between
    // v28.0.1 and v29.0.0; master had the 2026 code from 2025-11-07, and the
    // 28.0.2 nodes seen on the network follow the tip.
    min: { 'Bitcoin Cash Node': '28.0.2', 'BCH Unlimited': null },
  },
]

/** The most recent upgrade active at `tip` (the newest one when tip is unknown). */
export function activeUpgrade(tip?: number | null): NetworkUpgrade | undefined {
  if (tip == null) return NETWORK_UPGRADES[NETWORK_UPGRADES.length - 1]
  return NETWORK_UPGRADES.findLast((u) => tip > u.height)
}

/**
 * Tip of a set of reported heights: the highest height reported by at least
 * TIP_MIN_NODES nodes, else the maximum (same rule as the SQL in snapshot.ts).
 */
export function tipOf(heights: Iterable<[height: number | null, count: number]>): number | null {
  const m = new Map<number, number>()
  for (const [h, c] of heights) if (h != null) m.set(h, (m.get(h) ?? 0) + c)
  let best: number | null = null
  let max: number | null = null
  for (const [h, c] of m) {
    if (max == null || h > max) max = h
    if (c >= TIP_MIN_NODES && (best == null || h > best)) best = h
  }
  return best ?? max
}

/** A stall within a day (144 blocks) after an activation is attributed to that upgrade. */
const UPGRADE_WINDOW = 144

/**
 * Why/since when a node is stuck: the network upgrade it did not follow, or
 * else the approximate date of its last block (10-minute blocks back from the
 * tip at snapshot time). Null for nodes that are not stalled.
 */
export function stallLabel(
  height: number | null | undefined,
  tip: number | null | undefined,
  takenAt: string | Date,
): { label: string; detail?: string } | null {
  if (height == null || tip == null || consensusStatus(height, tip) !== 'stalled') return null
  const up = NETWORK_UPGRADES.find((u) => height >= u.height && height <= u.height + UPGRADE_WINDOW)
  if (up) return { label: up.label, detail: `${up.detail}; activated after block ${up.height.toLocaleString('en-US')}` }
  const t = new Date(new Date(takenAt).getTime() - (tip - height) * 600_000)
  return { label: `stuck since ~${t.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })}` }
}
