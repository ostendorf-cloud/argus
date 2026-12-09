import type { RepoKnowledge } from '../api/types'

/** The knowledge of a repository that was never read. */
export const noKnowledge: RepoKnowledge = {
  indexed: false,
  refreshed_at: null,
  error: '',
  note: '',
  has_agents_md: false,
  has_claude_md: false,
  has_skills_link: false,
  instruction_link: false,
  skill_count: 0,
  skill_problems: 0,
  has_concept: false,
  head_sha: '',
  refreshing: false,
  prepare_open: false,
}

/** The knowledge of a repository that was read, with the given fields changed. */
export function readKnowledge(fields: Partial<RepoKnowledge> = {}): RepoKnowledge {
  return { ...noKnowledge, indexed: true, refreshed_at: '2026-12-09T09:00:00Z', head_sha: '3f9c1d2a8b7e4c5d6f708192a3b4c5d6e7f80912', ...fields }
}
