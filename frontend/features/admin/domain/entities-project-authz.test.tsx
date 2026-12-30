import { describe, expect, it } from "vitest";
import { type AdminUser, type Project } from "../core/types";
import { emptyData } from "./catalog";
import { projectCanIssueKey } from "./entities";

describe("projectCanIssueKey", () => {
  it("ignores disabled developer and maintainer team links when the user also belongs to an active viewer team", () => {
    const data = emptyData();
    data.resources.teams = [
      { id: "team_viewer_active", kind: "teams", name: "Active Viewer Team", status: "active", fields: {} },
      { id: "team_dev_disabled", kind: "teams", name: "Disabled Developer Team", status: "disabled", fields: {} },
      { id: "team_maint_disabled", kind: "teams", name: "Disabled Maintainer Team", status: "disabled", fields: {} },
    ];
    const project: Project = {
      id: "prj_disabled_team_isolation",
      name: "Shared Project",
      status: "active",
      teams: [
        { project_id: "prj_disabled_team_isolation", team_id: "team_viewer_active", role: "viewer" },
        { project_id: "prj_disabled_team_isolation", team_id: "team_dev_disabled", role: "developer" },
        { project_id: "prj_disabled_team_isolation", team_id: "team_maint_disabled", role: "maintainer" },
      ],
    };

    const userWithDisabledDeveloper: AdminUser = {
      id: "usr_member",
      username: "member",
      name: "Member",
      email: "member@tokenhub.local",
      role: "user",
      team_ids: ["team_viewer_active", "team_dev_disabled"],
      status: "active",
    };
    const userWithDisabledMaintainer: AdminUser = {
      id: "usr_member_maint",
      username: "member-maint",
      name: "Member Maint",
      email: "member-maint@tokenhub.local",
      role: "user",
      team_ids: ["team_viewer_active", "team_maint_disabled"],
      status: "active",
    };
    const leaderWithDisabledMaintainer: AdminUser = {
      id: "usr_leader",
      username: "leader",
      name: "Leader",
      email: "leader@tokenhub.local",
      role: "team_leader",
      team_ids: ["team_viewer_active", "team_maint_disabled"],
      status: "active",
    };

    expect(projectCanIssueKey(data, project, userWithDisabledDeveloper)).toBe(false);
    expect(projectCanIssueKey(data, project, userWithDisabledMaintainer)).toBe(false);
    expect(projectCanIssueKey(data, project, leaderWithDisabledMaintainer)).toBe(false);
  });

  it("allows key issuance for active developer or maintainer team links and fails closed when teams are unloaded", () => {
    const data = emptyData();
    data.resources.teams = [
      { id: "team_dev_active", kind: "teams", name: "Active Developer Team", status: "active", fields: {} },
      { id: "team_maint_active", kind: "teams", name: "Active Maintainer Team", status: "active", fields: {} },
    ];
    const project: Project = {
      id: "prj_active_team",
      name: "Active Team Project",
      status: "active",
      teams: [
        { project_id: "prj_active_team", team_id: "team_dev_active", role: "developer" },
        { project_id: "prj_active_team", team_id: "team_maint_active", role: "maintainer" },
      ],
    };

    const devMember: AdminUser = {
      id: "usr_dev",
      username: "dev",
      name: "Dev",
      email: "dev@tokenhub.local",
      role: "user",
      team_ids: ["team_dev_active"],
      status: "active",
    };
    const maintMember: AdminUser = {
      id: "usr_maint_member",
      username: "maint-member",
      name: "Maint Member",
      email: "maint-member@tokenhub.local",
      role: "user",
      team_ids: ["team_maint_active"],
      status: "active",
    };

    expect(projectCanIssueKey(data, project, devMember)).toBe(true);
    expect(projectCanIssueKey(data, project, maintMember)).toBe(true);

    const unloadedData = emptyData();
    expect(projectCanIssueKey(unloadedData, project, devMember)).toBe(false);
  });
});
