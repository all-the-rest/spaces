import type { Deployment } from './types';

/** The backend lists newest first (created_at, then insertion order).
 * Rollback acts on the active source, not a row to restore. The next older
 * deployment of this slug is the exact target shown in the confirmation. */
export function previousDeployment(deployments: readonly Deployment[], source: Deployment): Deployment | undefined {
  if (!source.active) return undefined;
  const index = deployments.findIndex((deployment) => deployment.id === source.id);
  if (index < 0) return undefined;
  return deployments.slice(index + 1).find((deployment) =>
    deployment.project_id === source.project_id && deployment.slug === source.slug
  );
}
