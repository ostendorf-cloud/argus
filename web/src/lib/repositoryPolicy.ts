import type { RepositoryPolicy } from '../api/types'

/** The values the preset "Foreign repository" sets. */
export const FOREIGN_PRESET: Partial<RepositoryPolicy> = {
  write_agent_files: false,
  change_instruction_files: false,
  write_skills: false,
  write_decisions: false,
  write_concept: false,
  use_repository_knowledge: true,
  argus_merges: false,
  pull_request_mode: 'none',
  branch_done: 'owner',
}

/** True when every value of the preset is set, so the list can mark the repository as careful. */
export function isForeignPreset(policy: RepositoryPolicy): boolean {
  return (Object.keys(FOREIGN_PRESET) as (keyof RepositoryPolicy)[]).every((key) => policy[key] === FOREIGN_PRESET[key])
}
