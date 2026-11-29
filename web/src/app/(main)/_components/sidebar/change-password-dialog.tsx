"use client";

import { useI18n } from "@/lib/i18n";

import * as React from "react";

import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";

export function ChangePasswordDialog({
  open,
  onOpenChange,
}: {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
}) {
  const { t: uiText } = useI18n();
  const [oldPassword, setOldPassword] = React.useState("");
  const [newPassword, setNewPassword] = React.useState("");
  const [confirmPassword, setConfirmPassword] = React.useState("");
  const [error, setError] = React.useState("");
  const [saving, setSaving] = React.useState(false);

  // reset fields whenever the dialog closes
  React.useEffect(() => {
    if (!open) {
      setOldPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setError("");
    }
  }, [open]);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!oldPassword || !newPassword) {
      setError(uiText("请填写当前密码和新密码"));
      return;
    }
    if ([...newPassword].length < 8) {
      setError(uiText("密码长度至少 8 位"));
      return;
    }
    if (newPassword !== confirmPassword) {
      setError(uiText("两次输入的新密码不一致"));
      return;
    }
    setError("");
    setSaving(true);
    api
      .changePassword(oldPassword, newPassword)
      .then(() => {
        toast.success(uiText("密码已修改"));
        onOpenChange(false);
      })
      .catch((err) => setError(uiText("修改失败：{v0}", { v0: (err as Error).message })))
      .finally(() => setSaving(false));
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>{uiText("修改密码")}</DialogTitle>
            <DialogDescription>
              {uiText("用户名固定为")} <b>ARTEX</b>
              {uiText("。需先输入当前密码验证；当前浏览器保持登录，其他已签发会话在下次请求时失效。")}
            </DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-3 py-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="cp-old">{uiText("当前密码")}</Label>
              <Input
                id="cp-old"
                type="password"
                autoComplete="current-password"
                value={oldPassword}
                disabled={saving}
                onChange={(e) => {
                  setOldPassword(e.target.value);
                  if (error) setError("");
                }}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="cp-new">{uiText("新密码")}</Label>
              <Input
                id="cp-new"
                type="password"
                autoComplete="new-password"
                minLength={8}
                value={newPassword}
                disabled={saving}
                onChange={(e) => {
                  setNewPassword(e.target.value);
                  if (error) setError("");
                }}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="cp-confirm">{uiText("确认新密码")}</Label>
              <Input
                id="cp-confirm"
                type="password"
                autoComplete="new-password"
                minLength={8}
                value={confirmPassword}
                disabled={saving}
                onChange={(e) => {
                  setConfirmPassword(e.target.value);
                  if (error) setError("");
                }}
              />
            </div>
            {error ? (
              <p role="alert" className="text-destructive text-sm">
                {error}
              </p>
            ) : null}
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={saving}>
              {uiText("取消")}
            </Button>
            <Button type="submit" disabled={saving}>
              {saving ? uiText("修改中…") : uiText("确认修改")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
