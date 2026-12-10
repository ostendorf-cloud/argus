import type { RepoKnowledge, RepositoryPolicy } from '../api/types'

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

/** The settings of a repository that was never changed. */
export const defaultPolicy: RepositoryPolicy = {
  write_agent_files: true,
  change_instruction_files: true,
  write_skills: true,
  write_decisions: true,
  write_concept: true,
  use_repository_knowledge: true,
  argus_merges: true,
  pull_request_mode: 'ready',
  branch_done: 'owner',
  fork: '',
}

/** The knowledge of a repository that was read, with the given fields changed. */
export function readKnowledge(fields: Partial<RepoKnowledge> = {}): RepoKnowledge {
  return { ...noKnowledge, indexed: true, refreshed_at: '2026-12-09T09:00:00Z', head_sha: '3f9c1d2a8b7e4c5d6f708192a3b4c5d6e7f80912', ...fields }
}
