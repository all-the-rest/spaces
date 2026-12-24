import { api } from './api';
import type { NamedFile } from './tree';

export async function sha256Hex(data: ArrayBuffer): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', data);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

function localUploadPath(url: string): string {
  return url.replace(/^https?:\/\/[^/]+/i, '');
}

export async function uploadProjectFile(
  projectID: string,
  item: NamedFile,
  onState?: (path: string, state: string) => void
): Promise<void> {
  const { path, file } = item;
  onState?.(path, 'Prüfe…');
  const buffer = await file.arrayBuffer();
  const sha256 = await sha256Hex(buffer);
  const session = await api.createUploadSession({
    project_id: projectID,
    path: path,
    sha256: sha256,
    size: file.size
  });

  if (session.reuse_blob || !session.id) {
    await api.writeFiles(projectID, {
      mode: 'patch',
      files: [{ path, sha256, size: file.size, mime: file.type || undefined }]
    });
    onState?.(path, 'Übernommen');
    return;
  }

  if (!session.upload_url) throw new Error('Keine Upload-URL erhalten');
  onState?.(path, 'Lade hoch…');
  await api.putUpload(localUploadPath(session.upload_url), file);
  onState?.(path, 'Speichere…');
  await api.completeUpload(session.id);
  onState?.(path, 'Gespeichert');
}
