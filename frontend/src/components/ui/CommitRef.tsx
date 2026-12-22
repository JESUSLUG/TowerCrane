import type { ReactNode } from 'react'

/**
 * A commit and the repository it belongs to (towercrane-infra@a3e7963). A
 * project's manifests and code can live in different repositories, so a
 * commit alone doesn't say where to look. With link, it opens it on GitHub.
 */
export function CommitRef({ repo, sha, label, link }: { repo?: string; sha: string; label?: string; link?: boolean }) {
  const text = `${repo ? `${repo.split('/').pop()}@` : ''}${sha.slice(0, 7)}`
  const title = repo ? `${repo} at ${sha}` : sha
  return (
    <>
      {label && `${label} `}
      {link && repo ? (
        <a
          href={`https://github.com/${repo}/commit/${sha}`}
          target="_blank"
          rel="noreferrer"
          title={title}
          className="underline decoration-dotted underline-offset-2 hover:text-primary"
        >
          {text}
        </a>
      ) : (
        <span title={title}>{text}</span>
      )}
    </>
  )
}

interface OperationCommits {
  commit_sha?: string
  config_repo?: string
  source_commit_sha?: string
  source_repo?: string
}

/** An operation's commits, for a MetaLine: its code's first, then its manifests' when they are another commit. */
export function commitItems(op: OperationCommits, link?: boolean): ReactNode[] {
  if (!op.commit_sha) return []
  const code = op.source_commit_sha
  if (!code || (code === op.commit_sha && (!op.source_repo || op.source_repo === op.config_repo))) {
    return [<CommitRef repo={op.config_repo} sha={op.commit_sha} link={link} />]
  }
  return [
    <CommitRef label="code" repo={op.source_repo} sha={code} link={link} />,
    <CommitRef label="manifests" repo={op.config_repo} sha={op.commit_sha} link={link} />,
  ]
}
