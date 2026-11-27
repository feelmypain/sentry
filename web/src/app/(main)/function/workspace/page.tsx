"use client";

import * as React from "react";

import {
  DownloadIcon,
  FileIcon,
  FolderIcon,
  FolderPlusIcon,
  HardDriveIcon,
  RefreshCwIcon,
  SaveIcon,
  Trash2Icon,
  UploadIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { useCurrentUser } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { fmtBytes, fmtDateTime } from "@/lib/format";
import type { WorkspaceEntry, WorkspaceFile } from "@/lib/types";
import { cn } from "@/lib/utils";

type EditState = {
  file: WorkspaceFile;
  content: string;
  dirty: boolean;
  saving: boolean;
};

export default function WorkspacePage() {
  const currentUser = useCurrentUser();
  const canWrite = auth.hasPermission("workspace:write", currentUser);
  const [path, setPath] = React.useState("");
  const [entries, setEntries] = React.useState<WorkspaceEntry[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [edit, setEdit] = React.useState<EditState | null>(null);
  const [mkdirOpen, setMkdirOpen] = React.useState(false);
  const [mkdirName, setMkdirName] = React.useState("");
  const uploadRef = React.useRef<HTMLInputElement>(null);

  const load = React.useCallback((p: string) => {
    setLoading(true);
    api
      .workspaceList(p)
      .then((r) => {
        setEntries(Array.isArray(r?.entries) ? r.entries : []);
        setPath(r?.path ?? p);
      })
      .catch((e) => toast.error(`Failed to read directory: ${(e as Error).message}`))
      .finally(() => setLoading(false));
  }, []);

  React.useEffect(() => {
    load("");
  }, [load]);

  const crumbs = React.useMemo(() => {
    const parts = path ? path.split("/") : [];
    const acc: { name: string; path: string }[] = [{ name: "Workspace", path: "" }];
    let cur = "";
    for (const part of parts) {
      cur = cur ? `${cur}/${part}` : part;
      acc.push({ name: part, path: cur });
    }
    return acc;
  }, [path]);

  const openFile = (e: WorkspaceEntry) => {
    api
      .workspaceRead(e.path)
      .then((f) => setEdit({ file: f, content: f.content ?? "", dirty: false, saving: false }))
      .catch((err) => toast.error(`Failed to open file: ${(err as Error).message}`));
  };

  const saveFile = () => {
    if (!edit || !canWrite) return;
    setEdit({ ...edit, saving: true });
    api
      .workspaceWrite(edit.file.path, edit.content)
      .then(() => {
        toast.success("Saved");
        setEdit((cur) => (cur ? { ...cur, dirty: false, saving: false } : cur));
        load(path);
      })
      .catch((err) => {
        toast.error(`Save failed: ${(err as Error).message}`);
        setEdit((cur) => (cur ? { ...cur, saving: false } : cur));
      });
  };

  const del = (e: WorkspaceEntry) => {
    if (!canWrite) return;
    if (
      !window.confirm(
        `Delete ${e.dir ? "directory" : "file"} “${e.name}”?${e.dir ? " (including everything under it)" : ""}`,
      )
    )
      return;
    api
      .workspaceDelete(e.path)
      .then(() => {
        toast.success("Deleted");
        load(path);
      })
      .catch((err) => toast.error(`Delete failed: ${(err as Error).message}`));
  };

  const doUpload = (files: FileList | null) => {
    if (!canWrite || !files || files.length === 0) return;
    api
      .workspaceUpload(path, Array.from(files))
      .then((r) => {
        const count = r?.uploaded ?? files.length;
        toast.success(`Uploaded ${count} ${count === 1 ? "file" : "files"}`);
        load(path);
      })
      .catch((err) => toast.error(`Upload failed: ${(err as Error).message}`))
      .finally(() => {
        if (uploadRef.current) uploadRef.current.value = "";
      });
  };

  const doMkdir = () => {
    if (!canWrite) return;
    const name = mkdirName.trim();
    if (!name) return;
    const target = path ? `${path}/${name}` : name;
    api
      .workspaceMkdir(target)
      .then(() => {
        toast.success("Folder created");
        setMkdirOpen(false);
        setMkdirName("");
        load(path);
      })
      .catch((err) => toast.error(`Failed to create folder: ${(err as Error).message}`));
  };

  let editFooterLabel = "Read-only";
  if (canWrite) {
    editFooterLabel = edit?.dirty ? "Unsaved changes" : "Saved";
  }

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Workspace"
        description={
          canWrite
            ? "Browse, edit, upload, and download files in your workspace."
            : "Browse, preview, and download files in your workspace."
        }
        actions={
          <>
            {canWrite && (
              <>
                <Button variant="outline" size="sm" onClick={() => setMkdirOpen(true)}>
                  <FolderPlusIcon /> New folder
                </Button>
                <Button size="sm" onClick={() => uploadRef.current?.click()}>
                  <UploadIcon /> Upload
                </Button>
              </>
            )}
            <Button variant="outline" size="icon" className="size-8" onClick={() => load(path)} title="Refresh">
              <RefreshCwIcon className={cn("size-4", loading && "animate-spin")} />
            </Button>
            {canWrite && (
              <input ref={uploadRef} type="file" multiple className="hidden" onChange={(e) => doUpload(e.target.files)} />
            )}
          </>
        }
      />

      {/* Breadcrumb */}
      <div className="flex min-w-0 items-center gap-1 text-sm">
        <HardDriveIcon className="text-muted-foreground mr-1 size-4 shrink-0" />
        {crumbs.map((c, i) => (
          <React.Fragment key={c.path}>
            {i > 0 && <span className="text-muted-foreground">/</span>}
            <button
              type="button"
              onClick={() => load(c.path)}
              className={cn(
                "max-w-[160px] truncate rounded px-1.5 py-0.5 hover:bg-accent",
                i === crumbs.length - 1 ? "text-foreground font-medium" : "text-muted-foreground",
              )}
            >
              {c.name}
            </button>
          </React.Fragment>
        ))}
      </div>

      <Card className="py-0">
        <CardContent className="p-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead className="w-28 text-right">Size</TableHead>
                <TableHead className="w-40">Modified</TableHead>
                <TableHead className="w-24 text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {entries.length === 0 && (
                <TableRow>
                  <TableCell colSpan={4} className="text-muted-foreground py-10 text-center text-sm">
                    {loading ? "Loading…" : "This folder is empty."}
                  </TableCell>
                </TableRow>
              )}
              {entries.map((e) => (
                <TableRow key={e.path}>
                  <TableCell>
                    <button
                      type="button"
                      onClick={() => (e.dir ? load(e.path) : openFile(e))}
                      className="flex items-center gap-2 text-left hover:underline"
                    >
                      {e.dir ? (
                        <FolderIcon className="size-4 shrink-0 text-blue-500" />
                      ) : (
                        <FileIcon className="text-muted-foreground size-4 shrink-0" />
                      )}
                      <span className="truncate font-mono text-sm">{e.name}</span>
                    </button>
                  </TableCell>
                  <TableCell className="text-muted-foreground text-right font-mono text-xs">
                    {e.dir ? "—" : fmtBytes(e.size)}
                  </TableCell>
                  <TableCell className="text-muted-foreground text-xs">{fmtDateTime(e.mtime)}</TableCell>
                  <TableCell>
                    <div className="flex items-center justify-end gap-1">
                      {!e.dir && (
                        <Button
                          variant="ghost"
                          size="icon"
                          className="size-7"
                          title="Download"
                          onClick={() =>
                            api
                              .workspaceDownload(e.path)
                              .catch((err) => toast.error(`Download failed: ${(err as Error).message}`))
                          }
                        >
                          <DownloadIcon className="size-3.5" />
                        </Button>
                      )}
                      {canWrite && (
                        <Button
                          variant="ghost"
                          size="icon"
                          className="text-destructive size-7"
                          title="Delete"
                          onClick={() => del(e)}
                        >
                          <Trash2Icon className="size-3.5" />
                        </Button>
                      )}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {/* file view / edit */}
      <Sheet open={edit !== null} onOpenChange={(o) => !o && setEdit(null)}>
        <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-2xl">
          {edit && (
            <>
              <SheetHeader className="border-b p-4">
                <SheetTitle className="flex items-center gap-2 truncate font-mono text-sm">
                  <FileIcon className="size-4 shrink-0" />
                  <span className="truncate" title={edit.file.path}>
                    {edit.file.path}
                  </span>
                </SheetTitle>
                <span className="text-muted-foreground text-xs">{fmtBytes(edit.file.size)}</span>
              </SheetHeader>

              {edit.file.binary || edit.file.too_large ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
                  <p className="text-muted-foreground text-sm">
                    {edit.file.too_large
                      ? "File is too large to edit in the browser."
                      : "Binary files cannot be edited in the browser."}
                  </p>
                  <Button variant="outline" onClick={() => api.workspaceDownload(edit.file.path)}>
                    <DownloadIcon /> Download file
                  </Button>
                </div>
              ) : (
                <>
                  <div className="min-h-0 flex-1 p-3">
                    <Textarea
                      value={edit.content}
                      readOnly={!canWrite}
                      onChange={(ev) => {
                        if (!canWrite) return;
                        setEdit({ ...edit, content: ev.target.value, dirty: true });
                      }}
                      spellCheck={false}
                      className="h-full min-h-[50vh] resize-none font-mono text-xs leading-relaxed"
                    />
                  </div>
                  <SheetFooter className="flex-row items-center justify-between border-t p-3">
                    <span className="text-muted-foreground text-xs">{editFooterLabel}</span>
                    <div className="flex gap-2">
                      <Button variant="outline" onClick={() => api.workspaceDownload(edit.file.path)}>
                        <DownloadIcon /> Download
                      </Button>
                      {canWrite && (
                        <Button onClick={saveFile} disabled={!edit.dirty || edit.saving}>
                          <SaveIcon /> {edit.saving ? "Saving…" : "Save"}
                        </Button>
                      )}
                    </div>
                  </SheetFooter>
                </>
              )}
            </>
          )}
        </SheetContent>
      </Sheet>

      {/* new folder */}
      <Dialog open={mkdirOpen} onOpenChange={setMkdirOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>New folder</DialogTitle>
          </DialogHeader>
          <Input
            autoFocus
            value={mkdirName}
            onChange={(e) => setMkdirName(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && doMkdir()}
            placeholder="Folder name"
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => setMkdirOpen(false)}>
              Cancel
            </Button>
            <Button onClick={doMkdir} disabled={!mkdirName.trim()}>
              Create
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
