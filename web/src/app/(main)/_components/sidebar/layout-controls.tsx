"use client";

import { useId } from "react";

import { Settings } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { type FontKey, fontOptions } from "@/lib/fonts/registry";
import { useI18n } from "@/lib/i18n";
import type { ContentLayout, NavbarStyle, SidebarCollapsible, SidebarVariant } from "@/lib/preferences/layout";
import {
  applyContentLayout,
  applyFont,
  applyNavbarStyle,
  applySidebarCollapsible,
  applySidebarVariant,
} from "@/lib/preferences/layout-utils";
import { PREFERENCE_DEFAULTS } from "@/lib/preferences/preferences-config";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { THEME_PRESET_OPTIONS, type ThemeMode, type ThemePreset } from "@/lib/preferences/theme";
import { applyThemePreset } from "@/lib/preferences/theme-utils";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

export function LayoutControls() {
  const { t: uiText } = useI18n();
  const themePresetId = useId();
  const fontId = useId();
  const themeModeLabelId = useId();
  const pageLayoutLabelId = useId();
  const navbarLabelId = useId();
  const sidebarStyleLabelId = useId();
  const sidebarCollapseLabelId = useId();
  const themeMode = usePreferencesStore((s) => s.themeMode);
  const resolvedThemeMode = usePreferencesStore((s) => s.resolvedThemeMode);
  const setThemeMode = usePreferencesStore((s) => s.setThemeMode);
  const themePreset = usePreferencesStore((s) => s.themePreset);
  const setThemePreset = usePreferencesStore((s) => s.setThemePreset);
  const contentLayout = usePreferencesStore((s) => s.contentLayout);
  const setContentLayout = usePreferencesStore((s) => s.setContentLayout);
  const navbarStyle = usePreferencesStore((s) => s.navbarStyle);
  const setNavbarStyle = usePreferencesStore((s) => s.setNavbarStyle);
  const variant = usePreferencesStore((s) => s.sidebarVariant);
  const setSidebarVariant = usePreferencesStore((s) => s.setSidebarVariant);
  const collapsible = usePreferencesStore((s) => s.sidebarCollapsible);
  const setSidebarCollapsible = usePreferencesStore((s) => s.setSidebarCollapsible);
  const font = usePreferencesStore((s) => s.font);
  const setFont = usePreferencesStore((s) => s.setFont);

  const onThemePresetChange = (preset: ThemePreset) => {
    applyThemePreset(preset);
    setThemePreset(preset);
    void persistPreference("theme_preset", preset);
  };

  const onThemeModeChange = (mode: ThemeMode | "") => {
    if (!mode) return;
    setThemeMode(mode);
    void persistPreference("theme_mode", mode);
  };

  const onContentLayoutChange = (layout: ContentLayout | "") => {
    if (!layout) return;
    applyContentLayout(layout);
    setContentLayout(layout);
    void persistPreference("content_layout", layout);
  };

  const onNavbarStyleChange = (style: NavbarStyle | "") => {
    if (!style) return;
    applyNavbarStyle(style);
    setNavbarStyle(style);
    void persistPreference("navbar_style", style);
  };

  const onSidebarStyleChange = (value: SidebarVariant | "") => {
    if (!value) return;
    setSidebarVariant(value);
    applySidebarVariant(value);
    void persistPreference("sidebar_variant", value);
  };

  const onSidebarCollapseModeChange = (value: SidebarCollapsible | "") => {
    if (!value) return;
    setSidebarCollapsible(value);
    applySidebarCollapsible(value);
    void persistPreference("sidebar_collapsible", value);
  };

  const onFontChange = (value: FontKey | "") => {
    if (!value) return;
    applyFont(value);
    setFont(value);
    void persistPreference("font", value);
  };

  const handleRestore = () => {
    onThemePresetChange(PREFERENCE_DEFAULTS.theme_preset);
    onThemeModeChange(PREFERENCE_DEFAULTS.theme_mode);
    onContentLayoutChange(PREFERENCE_DEFAULTS.content_layout);
    onNavbarStyleChange(PREFERENCE_DEFAULTS.navbar_style);
    onSidebarStyleChange(PREFERENCE_DEFAULTS.sidebar_variant);
    onSidebarCollapseModeChange(PREFERENCE_DEFAULTS.sidebar_collapsible);
    onFontChange(PREFERENCE_DEFAULTS.font);
  };

  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button size="icon" aria-label={uiText("偏好设置")}>
          <Settings />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end">
        <div className="flex flex-col gap-5">
          <div className="space-y-1.5">
            <h4 className="font-medium text-sm leading-none">{uiText("偏好设置")}</h4>
            <p className="text-muted-foreground text-xs">{uiText("自定义控制台布局偏好。")}</p>
          </div>
          <div className="space-y-3 **:data-[slot=toggle-group]:w-full **:data-[slot=toggle-group-item]:flex-1 **:data-[slot=toggle-group-item]:text-xs">
            <div className="space-y-1">
              <Label htmlFor={themePresetId} className="font-medium text-xs">
                {uiText("主题预设")}
              </Label>
              <Select value={themePreset} onValueChange={onThemePresetChange}>
                <SelectTrigger id={themePresetId} size="sm" className="w-full text-xs">
                  <SelectValue placeholder={uiText("选择预设")} />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {THEME_PRESET_OPTIONS.map((preset) => (
                      <SelectItem key={preset.value} className="text-xs" value={preset.value}>
                        <span
                          className="size-2.5 rounded-full"
                          style={{
                            backgroundColor:
                              (resolvedThemeMode ?? "light") === "dark" ? preset.primary.dark : preset.primary.light,
                          }}
                        />
                        {preset.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1">
              <Label htmlFor={fontId} className="font-medium text-xs">
                {uiText("字体")}
              </Label>
              <Select value={font} onValueChange={onFontChange}>
                <SelectTrigger id={fontId} size="sm" className="w-full text-xs">
                  <SelectValue placeholder={uiText("选择字体")} />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {fontOptions.map((font) => (
                      <SelectItem key={font.key} className="text-xs" value={font.key}>
                        {font.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1">
              <Label id={themeModeLabelId} className="font-medium text-xs">
                {uiText("主题模式")}
              </Label>
              <ToggleGroup
                size="sm"
                spacing={0}
                variant="outline"
                type="single"
                aria-labelledby={themeModeLabelId}
                value={themeMode}
                onValueChange={onThemeModeChange}
              >
                <ToggleGroupItem value="light" aria-label={uiText("浅色")}>
                  {uiText("浅色")}
                </ToggleGroupItem>
                <ToggleGroupItem value="dark" aria-label={uiText("深色")}>
                  {uiText("深色")}
                </ToggleGroupItem>
                <ToggleGroupItem value="system" aria-label={uiText("跟随系统")}>
                  {uiText("跟随系统")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="space-y-1">
              <Label id={pageLayoutLabelId} className="font-medium text-xs">
                {uiText("页面布局")}
              </Label>
              <ToggleGroup
                size="sm"
                spacing={0}
                variant="outline"
                type="single"
                aria-labelledby={pageLayoutLabelId}
                value={contentLayout}
                onValueChange={onContentLayoutChange}
              >
                <ToggleGroupItem value="centered" aria-label={uiText("居中")}>
                  {uiText("居中")}
                </ToggleGroupItem>
                <ToggleGroupItem value="full-width" aria-label={uiText("全宽")}>
                  {uiText("全宽")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="space-y-1">
              <Label id={navbarLabelId} className="font-medium text-xs">
                {uiText("导航栏样式")}
              </Label>
              <ToggleGroup
                size="sm"
                spacing={0}
                variant="outline"
                type="single"
                aria-labelledby={navbarLabelId}
                value={navbarStyle}
                onValueChange={onNavbarStyleChange}
              >
                <ToggleGroupItem value="sticky" aria-label={uiText("吸顶")}>
                  {uiText("吸顶")}
                </ToggleGroupItem>
                <ToggleGroupItem value="scroll" aria-label={uiText("滚动")}>
                  {uiText("滚动")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="space-y-1">
              <Label id={sidebarStyleLabelId} className="font-medium text-xs">
                {uiText("侧边栏样式")}
              </Label>
              <ToggleGroup
                size="sm"
                spacing={0}
                variant="outline"
                type="single"
                aria-labelledby={sidebarStyleLabelId}
                value={variant}
                onValueChange={onSidebarStyleChange}
              >
                <ToggleGroupItem value="inset" aria-label={uiText("内嵌")}>
                  {uiText("内嵌")}
                </ToggleGroupItem>
                <ToggleGroupItem value="sidebar" aria-label={uiText("侧边栏")}>
                  {uiText("侧边栏")}
                </ToggleGroupItem>
                <ToggleGroupItem value="floating" aria-label={uiText("悬浮")}>
                  {uiText("悬浮")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <div className="space-y-1">
              <Label id={sidebarCollapseLabelId} className="font-medium text-xs">
                {uiText("侧边栏折叠模式")}
              </Label>
              <ToggleGroup
                size="sm"
                spacing={0}
                variant="outline"
                type="single"
                aria-labelledby={sidebarCollapseLabelId}
                value={collapsible}
                onValueChange={onSidebarCollapseModeChange}
              >
                <ToggleGroupItem value="icon" aria-label={uiText("图标")}>
                  {uiText("图标")}
                </ToggleGroupItem>
                <ToggleGroupItem value="offcanvas" aria-label={uiText("抽屉")}>
                  {uiText("抽屉")}
                </ToggleGroupItem>
              </ToggleGroup>
            </div>

            <Button type="button" size="sm" variant="outline" className="w-full text-xs" onClick={handleRestore}>
              {uiText("恢复默认")}
            </Button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
