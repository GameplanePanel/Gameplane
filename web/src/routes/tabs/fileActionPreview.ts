import { httpAction, type ActionRequest } from "@/lib/useServerActionDecisions";

type FileKind = "file" | "directory" | "new" | "browse-targets";

const operations: Record<string, string> = {
  list: "GET /servers/{name}/files/list",
  read: "GET /servers/{name}/files/read",
  download: "GET /servers/{name}/files/download",
  write: "POST /servers/{name}/files/write",
  create: "POST /servers/{name}/files/create",
  mkdir: "POST /servers/{name}/files/mkdir",
  upload: "PUT /servers/{name}/files/stream",
  delete: "DELETE /servers/{name}/files/delete",
  archiveDownload: "GET /servers/{name}/files/archive",
  archiveCreate: "POST /servers/{name}/files/archive",
};
export function fileRequest(verb: string, path: string, kind: FileKind): ActionRequest {
  return {
    ...httpAction("files." + verb, operations[verb]),
    selector: { path: path.replace(/^\/+/, "") || ".", mode: "exact" },
    value: kind,
  };
}
