import { createContext } from "react";
import type { Project } from "../../api/types";

export const ChangeProjects = createContext<readonly Pick<Project, "id" | "name">[] | undefined>(undefined);
