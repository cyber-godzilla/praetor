import { describe, it, expect, beforeEach } from "vitest";
import { store } from "./store.svelte";
import { Kind } from "./types";
import type { WireEvent } from "./types";
import { webFixtureEvents } from "./web-fixture";
import { COMPONENT_IDS } from "./layout";

function conn(state: "connected" | "disconnected", reason?: string): WireEvent[] {
  return [{ kind: Kind.Conn, conn: { state, reason } }];
}

const defaultProfileID = "b7782d7d-5e5d-54d7-8c66-3e3c9a3b1f50";

function testConfig(variables: Record<string, string> = {}, scrollback = 5000) {
  return {
    Commands: {},
    CharacterProfiles: {
      DefaultID: defaultProfileID,
      AutoSwitch: true,
      Profiles: [{
        ID: defaultProfileID,
        Name: "Default",
        Variables: variables,
        CustomViews: [],
        ActionSets: [],
        SelectedActionSetID: "",
      }],
    },
    UI: { Scrollback: scrollback },
  } as any;
}

const marcusProfileID = "2a764b7a-4145-44d9-9574-3bc2f0fe29cd";

describe("store connection routing", () => {
  beforeEach(() => {
    store.config = testConfig();
    store.activeCharacterProfileID = defaultProfileID;
    store.debug = false;
    store.rebuildTabs([]);
    store.resetSession();
    store.accounts = [];
    store.screen = "loading";
    store.disconnectNotice = "";
    store.connState = "disconnected";
  });

  it("routes to game on connect and clears any prior notice", () => {
    store.disconnectNotice = "stale";
    store.apply(conn("connected"));
    expect(store.screen).toBe("game");
    expect(store.disconnectNotice).toBe("");
  });

  it("user logout (empty reason) returns to login with no notice when no accounts", () => {
    store.accounts = [];
    store.apply(conn("disconnected", ""));
    expect(store.screen).toBe("login");
    expect(store.disconnectNotice).toBe("");
  });

  it("user logout returns to the account screen when accounts exist", () => {
    store.accounts = ["alice"];
    store.apply(conn("disconnected", ""));
    expect(store.screen).toBe("account");
    expect(store.disconnectNotice).toBe("");
  });

  it("dropped connection (reason) shows a notice on the bootup screen", () => {
    store.accounts = ["alice"];
    store.apply(conn("disconnected", "connection closed"));
    expect(store.screen).toBe("account");
    expect(store.disconnectNotice).toBe("connection closed");
  });

  it("returns to All after disconnect and reconnect with a custom view", () => {
    const customID = "reconnect-custom-view";
    const customViews = [{
      ID: customID, Name: "Chat", Visible: true, EchoCommands: false, Rules: [],
    }];
    store.characterProfile()!.CustomViews = customViews;
    store.rebuildTabs(customViews);
    // Custom views precede built-ins internally, regardless of display order.
    expect(store.tabs[0].id).toBe(customID);
    store.apply(conn("connected"));
    store.selectTabByID(COMPONENT_IDS.all);

    store.apply(conn("disconnected", "connection closed"));
    store.apply(conn("connected"));

    expect(store.tabs[store.activeTab]?.id).toBe(COMPONENT_IDS.all);
  });

  it.each(["", "connection closed"])("keeps only All history over a disconnect (%s)", (reason) => {
    store.rebuildTabs([{ ID: "chat", Name: "Chat", Visible: true, EchoCommands: false, Rules: [] }]);
    const text = (value: string): WireEvent => ({
      kind: Kind.Text, text: { text: value, segments: [{ text: value }], isEcho: false, timestamp: 0 },
    });
    store.apply([...conn("connected"), text("previous character")]);
    expect(store.viewByID("chat")!.lines.length).toBe(1);
    store.health = 42;
    store.apply([...conn("disconnected", reason), text("late event"), ...conn("connected"), text("new character")]);
    const all = store.viewByID(COMPONENT_IDS.all)!;
    expect(all.lines.range().map(row => row.segments[0].text)).toEqual(["previous character", "new character"]);
    expect(store.viewByID("chat")!.lines.range().map(row => row.segments[0].text)).toEqual(["new character"]);
    expect(store.health).toBeNull();
  });

  it("resetSession clears output, status, mode, and graphics", () => {
    store.apply(conn("connected"));
    store.apply([
      {
        kind: Kind.Text,
        text: { text: "hello", segments: [{ text: "hello" }], isEcho: false, timestamp: 0 },
      },
    ]);
    store.health = 42;
    store.mode = "hunt";
    store.minimap = "data:image/png;base64,AAAA";
    store.resetSession();
    expect(store.tabs.every((t) => t.lines.length === 0)).toBe(true);
    expect(store.health).toBe(null);
    expect(store.mode).toBe("");
    expect(store.minimap).toBe("");
  });

  it("ignores an in-game event that arrives after the disconnect event", () => {
    store.accounts = ["alice"];
    // In game, receive a status update.
    store.apply(conn("connected"));
    store.apply([{ kind: Kind.Status, status: { mode: "hunt" } }]);
    expect(store.mode).toBe("hunt");
    // Disconnect, then a late Status races in AFTER the Conn:disconnected event.
    store.apply(conn("disconnected", "connection closed"));
    expect(store.mode).toBe(""); // resetSession cleared it
    store.apply([{ kind: Kind.Status, status: { mode: "raid" } }]);
    expect(store.mode).toBe(""); // guard dropped the late event
    expect(store.screen).toBe("account"); // still on the bootup screen
  });

  it("applies in-game events normally while connected", () => {
    store.apply(conn("connected"));
    store.apply([{ kind: Kind.Status, status: { mode: "craft" } }]);
    expect(store.mode).toBe("craft");
  });

  it("applies saved variable changes to the local config", () => {
    store.config = testConfig();
    store.apply([{ kind: Kind.Variable, variable: { name: "speaker", value: "Apula" } }]);
    expect(store.characterProfile()?.Variables).toEqual({ speaker: "Apula" });
  });

  it("switches character-scoped state when the game selects a profile", () => {
    store.config = testConfig({ target: "default" });
    store.config!.CharacterProfiles.Profiles.push({
      ID: marcusProfileID,
      Name: "Marcus",
      Account: "playerone",
      CharacterNumber: 1,
      Variables: { target: "bandit" },
      CustomViews: [{ ID: "marcus-view", Name: "Marcus chat", Visible: true, EchoCommands: false, Rules: [] }],
      ActionSets: [{ ID: "marcus-actions", Name: "Marcus actions", Buttons: [] }],
      SelectedActionSetID: "marcus-actions",
    });
    store.config!.DisplayProfiles = {
      DefaultID: "default-layout",
      Profiles: [
        {
          ID: "default-layout", Name: "Default", CharacterProfileID: "", SidebarsVisible: true,
          Main: [{ ComponentID: "all", SidebarHeight: 0, Collapsed: false }], Bench: [], Sidebars: [],
        },
        {
          ID: "marcus-layout", Name: "Marcus", CharacterProfileID: marcusProfileID, SidebarsVisible: false,
          Main: [{ ComponentID: "marcus-view", SidebarHeight: 0, Collapsed: false }], Bench: [], Sidebars: [],
        },
      ],
    };
    store.apply(conn("connected"));
    store.addLocalLine("before character switch");

    store.apply([{
      kind: Kind.CharacterProfile,
      characterProfile: { id: marcusProfileID, name: "Marcus" },
    }]);

    expect(store.viewByID(COMPONENT_IDS.all)?.lines.at(-1)?.segments[0].text).toBe("before character switch");
    expect(store.activeCharacterProfileID).toBe(marcusProfileID);
    expect(store.characterProfile()?.Variables).toEqual({ target: "bandit" });
    expect(store.selectedActionSetID).toBe("marcus-actions");
    expect(store.tabs.some((tab) => tab.id === "marcus-view")).toBe(true);
    expect(store.displayProfile()?.ID).toBe("marcus-layout");
    expect(store.mainTabs().map((tab) => tab.name)).toEqual(["Marcus chat"]);
    expect(store.displayMode).toBe("off");
  });

  it("keeps variables independent while resolving inherited collections", () => {
    store.config = testConfig({ weapon: "gladius", stance: "guard" });
    store.config!.UI.QuickCycleModes = ["disable", "combat"];
    store.config!.Commands.HighPriority = ["flee"];
    store.defaultCharacterProfile()!.ActionSets = [{ ID: "global", Name: "Global", Buttons: [] }];
    store.config!.CharacterProfiles.Profiles.push({
      ID: marcusProfileID,
      Name: "Marcus",
      Variables: { weapon: "spear" },
      CustomViews: [],
      ActionSetsMode: "inherit",
      ActionSets: [],
      SelectedActionSetID: "global",
      QuickCycleMode: "customize",
      QuickCycleModes: [],
      PriorityCommandsMode: "inherit",
      HighPriority: [],
    });
    store.activeCharacterProfileID = marcusProfileID;

    expect(store.resolvedVariables()).toEqual({ weapon: "spear" });
    expect(store.resolvedActionSets().map((set) => set.ID)).toEqual(["global"]);
    expect(store.resolvedQuickCycleModes()).toEqual([]);
    expect(store.resolvedHighPriority()).toEqual(["flee"]);

    store.defaultCharacterProfile()!.Variables!.stance = "attack";
    store.defaultCharacterProfile()!.ActionSets![0].Name = "Renamed";
    expect(store.resolvedVariables().stance).toBeUndefined();
    expect(store.resolvedActionSets()[0].Name).toBe("Renamed");
  });

  it("keeps each character variable list independent from Default", () => {
    store.config = testConfig({ weapon: "gladius", stance: "guard" });
    store.config!.CharacterProfiles.Profiles.push({
      ID: marcusProfileID,
      Name: "Marcus",
      Variables: { weapon: "spear" },
      CustomViews: [],
      ActionSets: [],
      SelectedActionSetID: "",
    });
    store.activeCharacterProfileID = marcusProfileID;

    expect(store.resolvedVariables()).toEqual({ weapon: "spear" });
    store.defaultCharacterProfile()!.Variables!.stance = "aggressive";
    expect(store.resolvedVariables()).toEqual({ weapon: "spear" });
  });

  it("selects All only when the game changes character profiles", () => {
    const defaultProfile = store.characterProfile()!;
    const thinkOOCID = "shared-think-ooc";
    defaultProfile.CustomViews = [{
      ID: thinkOOCID,
      Name: "Think/OOC",
      Visible: true,
      EchoCommands: false,
      Rules: [],
    }];
    store.config!.CharacterProfiles.Profiles.push({
      ID: marcusProfileID,
      Name: "Marcus",
      Variables: {},
      CustomViews: [{
        ID: thinkOOCID,
        Name: "Think/OOC",
        Visible: true,
        EchoCommands: false,
        Rules: [],
      }],
      ActionSets: [],
      SelectedActionSetID: "",
    });
    store.config!.DisplayProfiles = {
      DefaultID: "default-layout",
      Profiles: [
        {
          ID: "default-layout", Name: "Default", CharacterProfileID: "", SidebarsVisible: true,
          Main: [
            { ComponentID: COMPONENT_IDS.all, SidebarHeight: 0, Collapsed: false },
            { ComponentID: thinkOOCID, SidebarHeight: 0, Collapsed: false },
          ],
          Bench: [], Sidebars: [],
        },
        {
          ID: "marcus-layout", Name: "Marcus", CharacterProfileID: marcusProfileID, SidebarsVisible: true,
          Main: [
            { ComponentID: COMPONENT_IDS.all, SidebarHeight: 0, Collapsed: false },
            { ComponentID: thinkOOCID, SidebarHeight: 0, Collapsed: false },
          ],
          Bench: [], Sidebars: [],
        },
      ],
    };
    store.rebuildTabs(defaultProfile.CustomViews);
    store.apply(conn("connected"));
    store.selectTabByID(thinkOOCID);

    store.apply([{
      kind: Kind.CharacterProfile,
      characterProfile: { id: marcusProfileID, name: "Marcus" },
    }]);

    expect(store.tabs[store.activeTab]?.id).toBe(COMPONENT_IDS.all);

    store.selectTabByID(thinkOOCID);
    store.apply([{
      kind: Kind.CharacterProfile,
      characterProfile: { id: defaultProfileID, name: "Default" },
    }]);

    expect(store.tabs[store.activeTab]?.id).toBe(COMPONENT_IDS.all);

    store.selectTabByID(thinkOOCID);
    const toastCount = store.toasts.length;
    store.apply([{
      kind: Kind.CharacterProfile,
      characterProfile: { id: defaultProfileID, name: "Default" },
    }]);

    expect(store.tabs[store.activeTab]?.id).toBe(thinkOOCID);
    expect(store.toasts).toHaveLength(toastCount);
  });

  it("routes custom views using live variables and shared wildcard escapes", () => {
    store.config = testConfig({ target: "Apula" });
    store.rebuildTabs([{ Name: "Loot", Visible: true, EchoCommands: true, Rules: [
      { Pattern: "${target} dropped \\*", Include: true, Active: true },
    ] }] as any);
    store.apply(conn("connected"));
    store.apply([{ kind: Kind.Text, text: { text: "Apula dropped *", segments: [{ text: "Apula dropped *" }], isEcho: false, timestamp: 0 } }]);
    expect(store.tabs.find((tab) => tab.name === "Loot")?.lines).toHaveLength(1);

    store.characterProfile()!.Variables!.target = "Constantine";
    store.apply([{ kind: Kind.Text, text: { text: "Apula dropped *", segments: [{ text: "Apula dropped *" }], isEcho: false, timestamp: 0 } }]);
    expect(store.tabs.find((tab) => tab.name === "Loot")?.lines).toHaveLength(1);
  });

  it("preserves a Custom View buffer across rename and placement rebuild", () => {
    store.config = testConfig();
    store.rebuildTabs([{ ID: "custom-chat", Name: "Chat", Visible: true, EchoCommands: false, Rules: [] }]);
    store.apply(conn("connected"));
    store.apply([{ kind: Kind.Text, text: { text: "hello", segments: [{ text: "hello" }], isEcho: false, timestamp: 0 } }]);

    store.rebuildTabs([{ ID: "custom-chat", Name: "Renamed", Visible: true, EchoCommands: false, Rules: [] }]);
    const view = store.viewByID("custom-chat");
    expect(view?.name).toBe("Renamed");
    expect(view?.lines.range().map((line) => line.segments[0].text)).toEqual(["hello"]);
  });

  it("installs the complete web fixture atomically and idempotently", () => {
    store.debug = true;
    store.rebuildTabs([]);
    store.installSnapshot(webFixtureEvents);
    const firstLineCount = store.tabs.find((tab) => tab.kind === "all")?.lines.length;
    expect(store.connState).toBe("connected");
    expect(store.mode).toBe("fixture");
    expect(store.health).toBe(80);
    expect(store.fatigue).toBe(60);
    expect(store.encumbrance).toBe(40);
    expect(store.satiation).toBe(20);
    expect(store.lightingRaw).toBe(23);
    expect(store.minimap).toContain("data:image/png");
    expect(store.compass).toContain("data:image/png");

    store.installSnapshot(webFixtureEvents);
    expect(store.tabs.find((tab) => tab.kind === "all")?.lines.length).toBe(firstLineCount);
  });

  it("caps scrollback with a batched front-trim (never far above cap, newest kept)", () => {
    store.config = testConfig({}, 50);
    store.rebuildTabs([]);
    store.apply(conn("connected"));

    for (let i = 0; i < 500; i++) {
      store.apply([
        {
          kind: Kind.Text,
          text: { text: `line ${i}`, segments: [{ text: `line ${i}` }], isEcho: false, timestamp: 0 },
        },
      ]);
    }

    const all = store.tabs.find((t) => t.kind === "all")!;
    // Bounded by cap + one trim chunk, and never below cap once past it.
    expect(all.lines.length).toBeLessThanOrEqual(50 + 256);
    expect(all.lines.length).toBeGreaterThanOrEqual(50);
    // The most recent line is always retained.
    const last = all.lines.at(-1)!;
    expect(last.segments[0].text).toBe("line 499");
  });
});

describe("addLocalLine", () => {
  it("appends a dim informational line to the All tab", () => {
    store.rebuildTabs([]);
    const all = store.tabs.find((t) => t.kind === "all")!;
    const before = all.lines.length;
    store.addLocalLine("Note A — hello");
    expect(all.lines.length).toBe(before + 1);
    const last = all.lines.at(-1)!;
    expect(last.segments[0].text).toBe("Note A — hello");
    expect(last.isEcho).toBe(false);
  });
});
