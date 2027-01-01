import { describe, expect, it } from "vitest";
import { loadPlanForView } from "../core/data-loading";
import { type AdminUser, type Project } from "../core/types";
import { emptyData } from "./catalog";
import { projectCanIssueKey, projectSelectOptions } from "./entities";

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

  it("allows key issuance for active developer or maintainer team links and fails closed when teams are unloaded without server capabilities", () => {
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

  it("keeps eligible secondary-team projects visible when team_leader teams directory only contains the primary team, and hides disabled secondary team grants", () => {
    const leader: AdminUser = {
      id: "usr_multi_team_leader",
      username: "multi-leader",
      name: "Multi Team Leader",
      email: "multi-leader@tokenhub.local",
      role: "team_leader",
      team_id: "team_primary_viewer",
      team_ids: ["team_primary_viewer", "team_secondary_dev"],
      status: "active",
    };
    const activeSecondaryProject: Project = {
      id: "prj_secondary_active",
      name: "Secondary Active Dev Project",
      team_id: "team_primary_viewer",
      status: "active",
      teams: [
        { project_id: "prj_secondary_active", team_id: "team_primary_viewer", role: "viewer" },
        { project_id: "prj_secondary_active", team_id: "team_secondary_dev", role: "developer" },
      ],
      effective_role: "developer",
      can_issue_api_keys: true,
    };
    const disabledSecondaryProject: Project = {
      id: "prj_secondary_disabled",
      name: "Secondary Disabled Dev Project",
      team_id: "team_primary_viewer",
      status: "active",
      teams: [
        { project_id: "prj_secondary_disabled", team_id: "team_primary_viewer", role: "viewer" },
        { project_id: "prj_secondary_disabled", team_id: "team_secondary_disabled", role: "developer" },
      ],
      effective_role: "viewer",
      can_issue_api_keys: false,
    };

    const data = emptyData();
    data.projects = [activeSecondaryProject, disabledSecondaryProject];
    // Matches GET /api/admin/resources/teams for team_leader: only the primary team is returned.
    data.resources.teams = [
      { id: "team_primary_viewer", kind: "teams", name: "Primary Viewer Team", status: "active", fields: {} },
    ];

    expect(projectCanIssueKey(data, activeSecondaryProject, leader)).toBe(true);
    expect(projectCanIssueKey(data, disabledSecondaryProject, leader)).toBe(false);
    expect(projectSelectOptions(data, leader).map((option) => option.value)).toEqual(["prj_secondary_active"]);
  });

  it("keeps primary-team projects visible when opening Quick Access directly without loading teams, while keeping disabled-team grants hidden", () => {
    const leader: AdminUser = {
      id: "usr_quick_leader",
      username: "quick-leader",
      name: "Quick Leader",
      email: "quick-leader@tokenhub.local",
      role: "team_leader",
      team_id: "team_primary_active",
      team_ids: ["team_primary_active", "team_disabled_grant"],
      status: "active",
    };
    const gatewayPlan = loadPlanForView(leader, "gateway");
    expect(gatewayPlan.overview).toBe(true);
    expect(gatewayPlan.resources).toContain("project-members");
    expect(gatewayPlan.resources).not.toContain("teams");

    const eligibleProject: Project = {
      id: "prj_quick_primary",
      name: "Quick Primary Project",
      team_id: "team_primary_active",
      status: "active",
      teams: [
        { project_id: "prj_quick_primary", team_id: "team_primary_active", role: "team_leader" },
      ],
      effective_role: "maintainer",
      can_issue_api_keys: true,
    };
    const disabledTeamProject: Project = {
      id: "prj_quick_disabled_team",
      name: "Disabled Team Only Project",
      team_id: "team_primary_active",
      status: "active",
      teams: [
        { project_id: "prj_quick_disabled_team", team_id: "team_primary_active", role: "viewer" },
        { project_id: "prj_quick_disabled_team", team_id: "team_disabled_grant", role: "developer" },
      ],
      effective_role: "viewer",
      can_issue_api_keys: false,
    };

    const gatewayData = emptyData();
    gatewayData.projects = [eligibleProject, disabledTeamProject];
    gatewayData.resources["project-members"] = [];

    expect(projectSelectOptions(gatewayData, leader).map((option) => option.value)).toEqual(["prj_quick_primary"]);
    expect(projectCanIssueKey(gatewayData, eligibleProject, leader)).toBe(true);
    expect(projectCanIssueKey(gatewayData, disabledTeamProject, leader)).toBe(false);
  });
});
