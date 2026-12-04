import { api, query } from "./client";

export type DirectoryPage = {
  node_id: "local";
  path: string;
  parent_path?: string;
  selectable: boolean;
  items: { name: string; path: string }[];
  truncated: boolean;
};

export const directoriesPath = (path?: string) => query(`${api}/fs/directories`, { path });
