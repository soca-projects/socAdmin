// @soleil-clems: Frontend - Database connection page
import { useState, useEffect, useCallback } from "react";
import mysqlLogo from "@/assets/mysql-logo.svg";
import postgresqlLogo from "@/assets/postgresql-logo.svg";
import mongodbLogo from "@/assets/mongodb-logo.svg";
import { useForm, Controller } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { connectSchema, dbTypes, type ConnectFormData } from "@/schemas/connect.schema";
import { useConnect } from "@/hooks/mutations/use-connect";
import { useConnectionStore } from "@/stores/connection.store";
import { useSystemInfo } from "@/hooks/queries/use-system-info";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { connectionRequest, type SavedConnection } from "@/requests/connection.request";
import { databaseRequest } from "@/requests/database.request";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ThemeToggle } from "@/components/theme-toggle";

const defaultPorts: Record<string, number> = {
  mysql: 8889,
  postgresql: 5432,
  mongodb: 27017,
};

const dbLabels: Record<string, string> = {
  mysql: "MySQL / MariaDB",
  postgresql: "PostgreSQL",
  mongodb: "MongoDB",
};

const dbLogos: Record<string, string> = {
  mysql: mysqlLogo,
  postgresql: postgresqlLogo,
  mongodb: mongodbLogo,
};

function isServiceDown(msg: string): boolean {
  const lower = msg.toLowerCase();
  return lower.includes("connection refused") ||
    lower.includes("no such host") ||
    lower.includes("i/o timeout") ||
    lower.includes("network is unreachable") ||
    lower.includes("no route to host");
}

type Props = {
  onOpenAdmin?: () => void;
};

export default function ConnectPage({ onOpenAdmin }: Props = {}) {
  const connectMutation = useConnect();
  const setConnected = useConnectionStore((s) => s.setConnected);
  const { data: systemInfo } = useSystemInfo();
  const queryClient = useQueryClient();
  const [saveDialogOpen, setSaveDialogOpen] = useState(false);
  const [saveName, setSaveName] = useState("");
  const [pendingSave, setPendingSave] = useState<ConnectFormData | null>(null);

  const { data: savedConnections } = useQuery<SavedConnection[]>({
    queryKey: ["saved-connections"],
    queryFn: connectionRequest.listSaved,
  });

  const { data: preconfigured } = useQuery({
    queryKey: ["preconfigured-connections"],
    queryFn: databaseRequest.listPreconfigured,
  });

  const useSavedMutation = useMutation({
    mutationFn: (id: number) => connectionRequest.useSaved(id),
  });

  const deleteSavedMutation = useMutation({
    mutationFn: (id: number) => connectionRequest.deleteSaved(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["saved-connections"] }),
  });

  const saveConnectionMutation = useMutation({
    mutationFn: (data: { name: string; type: string; host: string; port: number; user: string; password: string }) =>
      connectionRequest.save(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["saved-connections"] });
      setSaveDialogOpen(false);
      setSaveName("");
      setPendingSave(null);
    },
  });

  const {
    register,
    handleSubmit,
    control,
    setValue,
    watch,
    formState: { errors },
  } = useForm<ConnectFormData>({
    resolver: zodResolver(connectSchema),
    defaultValues: {
      host: "127.0.0.1",
      port: 3306,
      user: "",
      password: "",
      type: "mysql",
    },
  });

  const selectedType = watch("type");

  // Started by Soca Manager with no engine installed: the API returns an
  // empty list (in Docker it lists every engine instead).
  const noLocalEngine = Array.isArray(systemInfo?.installed_sgbd) && systemInfo.installed_sgbd.length === 0;

  // Filter DB types to only show installed engines
  const availableTypes = systemInfo?.installed_sgbd?.length
    ? dbTypes.filter((t) => systemInfo.installed_sgbd.includes(t))
    : dbTypes;

  const handleTypeChange = useCallback((value: ConnectFormData["type"], onChange: (value: string) => void) => {
    onChange(value);
    setValue("port", defaultPorts[value] || 3306);
    connectMutation.reset();
    setValue("user", "");
    setValue("password", "");
  }, [setValue, connectMutation]);

  // Switch to first available type if current selection isn't installed
  useEffect(() => {
    if (availableTypes.length > 0 && !availableTypes.includes(selectedType as typeof availableTypes[number])) {
      handleTypeChange(availableTypes[0], (v: string) => setValue("type", v as ConnectFormData["type"]));
    }
  }, [availableTypes, handleTypeChange, selectedType, setValue]);

  // Auto-select first preconfigured connection when data loads
  useEffect(() => {
    if (preconfigured && preconfigured.length > 0) {
      const first = preconfigured[0];
      setValue("type", first.type as ConnectFormData["type"]);
      setValue("host", first.host);
      setValue("port", first.port);
      setValue("user", "");
      setValue("password", "");
    }
  }, [preconfigured, setValue]);

  const onSubmit = (data: ConnectFormData) => {
    connectMutation.mutate(data, {
      onSuccess: () => {
        setConnected(data.host, data.port, data.user, data.type);
      },
    });
  };

  const handleSaveAndConnect = (data: ConnectFormData) => {
    setPendingSave(data);
    setSaveName(`${dbLabels[data.type] || data.type} - ${data.host}`);
    setSaveDialogOpen(true);
  };

  const confirmSave = () => {
    if (!pendingSave || !saveName.trim()) return;
    saveConnectionMutation.mutate({
      name: saveName.trim(),
      type: pendingSave.type,
      host: pendingSave.host,
      port: pendingSave.port,
      user: pendingSave.user,
      password: pendingSave.password,
    });
    // Also connect
    connectMutation.mutate(pendingSave, {
      onSuccess: () => {
        setConnected(pendingSave!.host, pendingSave!.port, pendingSave!.user, pendingSave!.type);
      },
    });
  };

  const handleUseSaved = (conn: SavedConnection) => {
    useSavedMutation.mutate(conn.id, {
      onSuccess: () => {
        setConnected(conn.host, conn.port, conn.user, conn.type);
      },
    });
  };

  // Filter saved connections to only show installed DB types
  const filteredSavedConnections = savedConnections?.filter(
    (conn) => !systemInfo?.installed_sgbd?.length || systemInfo.installed_sgbd.includes(conn.type)
  );
  const hasSaved = filteredSavedConnections && filteredSavedConnections.length > 0;

  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4 py-6 sm:p-6 relative">
      <div className="absolute top-3 right-3 sm:top-4 sm:right-4 flex items-center gap-1">
        {onOpenAdmin && (
          <Button
            variant="ghost"
            size="sm"
            onClick={onOpenAdmin}
            className="h-8 text-xs gap-1.5"
          >
            <span className="inline-block w-1.5 h-1.5 rounded-full bg-emerald-500" />
            Admin settings
          </Button>
        )}
        <ThemeToggle />
      </div>

      <div className="w-full max-w-lg space-y-8">
        <div className="text-center">
          <h1 className="text-2xl font-bold tracking-tight text-primary">socAdmin</h1>
          <p className="text-sm text-muted-foreground mt-1">
            Connect to a database server
          </p>
        </div>

        {/* Pre-configured connections from env vars — click to pre-fill form */}
        {preconfigured && preconfigured.length > 0 && (
          <div>
            <p className="text-xs font-medium text-muted-foreground uppercase tracking-wider mb-2">
              Pre-configured
            </p>
            <div className="flex flex-col sm:flex-row gap-2">
              {preconfigured.map((pc) => (
                <button
                  key={pc.type}
                  type="button"
                  onClick={() => {
                    setValue("type", pc.type as ConnectFormData["type"]);
                    setValue("host", pc.host);
                    setValue("port", pc.port);
                    setValue("user", "");
                    setValue("password", "");
                    connectMutation.reset();
                  }}
                  className={`flex flex-1 items-center justify-center gap-2 px-3 py-2.5 rounded-md text-sm font-medium whitespace-nowrap transition-colors border ${
                    selectedType === pc.type
                      ? "bg-primary text-primary-foreground border-primary"
                      : pc.type === "mysql" ? "border-db-mysql/30 bg-db-mysql/5 hover:bg-db-mysql/10 text-db-mysql" :
                        pc.type === "postgresql" ? "border-db-postgresql/30 bg-db-postgresql/5 hover:bg-db-postgresql/10 text-db-postgresql" :
                        "border-db-mongodb/30 bg-db-mongodb/5 hover:bg-db-mongodb/10 text-db-mongodb"
                  }`}
                >
                  <span className={`w-6 h-6 rounded text-xs font-bold flex items-center justify-center ${
                    selectedType === pc.type ? "bg-primary-foreground/20 text-primary-foreground" :
                    pc.type === "mysql" ? "bg-db-mysql/10" :
                    pc.type === "postgresql" ? "bg-db-postgresql/10" :
                    "bg-db-mongodb/10"
                  }`}>
                    <img src={dbLogos[pc.type]} alt={pc.type} className="w-4 h-4" />
                  </span>
                  {dbLabels[pc.type] || pc.type}
                </button>
              ))}
            </div>
          </div>
        )}

        {/* Saved connections */}
        {hasSaved && (
          <div>
            <p className="text-xs font-medium text-muted-foreground uppercase tracking-wider mb-2">
              Saved Connections
            </p>
            <div className="border border-border rounded divide-y divide-border">
              {filteredSavedConnections.map((conn) => (
                <div
                  key={conn.id}
                  className="flex items-center justify-between px-3 py-2.5 hover:bg-accent/40 transition-colors group"
                >
                  <button
                    type="button"
                    onClick={() => handleUseSaved(conn)}
                    disabled={useSavedMutation.isPending}
                    className="flex items-center gap-3 text-left flex-1 min-w-0"
                  >
                    <span className={`w-7 h-7 rounded text-[10px] font-bold flex items-center justify-center shrink-0 ${
                      conn.type === "mysql" ? "bg-db-mysql/10 text-db-mysql" :
                      conn.type === "postgresql" ? "bg-db-postgresql/10 text-db-postgresql" :
                      "bg-db-mongodb/10 text-db-mongodb"
                    }`}>
                      <img src={dbLogos[conn.type]} alt={conn.type} className="w-4 h-4" />
                    </span>
                    <div className="min-w-0">
                      <p className="text-sm font-medium truncate">{conn.name}</p>
                      <p className="text-[11px] text-muted-foreground truncate">
                        {conn.user}@{conn.host}:{conn.port}
                      </p>
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={(e) => { e.stopPropagation(); deleteSavedMutation.mutate(conn.id); }}
                    className="text-[11px] text-muted-foreground hover:text-destructive transition-colors sm:opacity-0 sm:group-hover:opacity-100 shrink-0 ml-2"
                  >
                    Delete
                  </button>
                </div>
              ))}
            </div>
            {useSavedMutation.isError && (
              <div className="text-xs bg-destructive/10 px-3 py-2.5 rounded-md mt-2 space-y-1">
                <p className="text-destructive font-medium">
                  {isServiceDown(useSavedMutation.error.message)
                    ? "Cannot reach the database — check that the service is running."
                    : useSavedMutation.error.message}
                </p>
              </div>
            )}
            {deleteSavedMutation.isError && (
              <div className="text-xs bg-destructive/10 px-3 py-2.5 rounded-md mt-2">
                <p className="text-destructive font-medium">
                  {deleteSavedMutation.error.message}
                </p>
              </div>
            )}
            <div className="flex items-center gap-3 my-5">
              <div className="flex-1 h-px bg-border" />
              <span className="text-[11px] text-muted-foreground">or connect manually</span>
              <div className="flex-1 h-px bg-border" />
            </div>
          </div>
        )}

        {noLocalEngine && !(preconfigured && preconfigured.length > 0) ? (
          <div className="rounded-lg border border-border bg-card px-6 py-8 text-center space-y-2">
            <p className="text-sm font-medium">No database found on this computer</p>
            <p className="text-xs text-muted-foreground">
              Install MySQL, PostgreSQL or MongoDB from Soca Manager, in the Databases tab.
            </p>
          </div>
        ) : (<>
        {/* DB type selector — hidden when preconfigured connections exist */}
        {!(preconfigured && preconfigured.length > 0) && <Controller
          name="type"
          control={control}
          render={({ field }) => (
            <div className="flex flex-col sm:flex-row gap-2">
              {availableTypes.map((t) => (
                <button
                  key={t}
                  type="button"
                  onClick={() => handleTypeChange(t, field.onChange)}
                  className={`flex flex-1 items-center justify-center gap-2 px-3 py-2.5 rounded-md text-sm font-medium whitespace-nowrap transition-colors border ${
                    selectedType === t
                      ? "bg-primary text-primary-foreground border-primary"
                      : t === "mysql" ? "border-db-mysql/30 bg-db-mysql/5 hover:bg-db-mysql/10 text-db-mysql"
                      : t === "postgresql" ? "border-db-postgresql/30 bg-db-postgresql/5 hover:bg-db-postgresql/10 text-db-postgresql"
                      : "border-db-mongodb/30 bg-db-mongodb/5 hover:bg-db-mongodb/10 text-db-mongodb"
                  }`}
                >
                  <span className={`w-6 h-6 rounded text-xs font-bold flex items-center justify-center ${
                    selectedType === t
                      ? "bg-primary-foreground/20 text-primary-foreground"
                      : t === "mysql" ? "bg-db-mysql/15"
                      : t === "postgresql" ? "bg-db-postgresql/15"
                      : "bg-db-mongodb/15"
                  }`}>
                    <img src={dbLogos[t]} alt={t} className="w-4 h-4" />
                  </span>
                  {dbLabels[t]}
                </button>
              ))}
            </div>
          )}
        />}

        <form onSubmit={handleSubmit(onSubmit)} className="space-y-4">
          <div className="grid grid-cols-3 gap-3">
            <div className="col-span-2 space-y-1.5">
              <Label htmlFor="host" className="text-xs font-medium">Host</Label>
              <Input id="host" className="h-9" {...register("host")} />
              {errors.host && (
                <p className="text-xs text-destructive">{errors.host.message}</p>
              )}
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="port" className="text-xs font-medium">Port</Label>
              <Input id="port" type="number" className="h-9" {...register("port", { valueAsNumber: true })} />
              {errors.port && (
                <p className="text-xs text-destructive">{errors.port.message}</p>
              )}
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label htmlFor="user" className="text-xs font-medium">User</Label>
              <Input id="user" className="h-9" {...register("user")} />
              {errors.user && (
                <p className="text-xs text-destructive">{errors.user.message}</p>
              )}
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="password" className="text-xs font-medium">Password</Label>
              <Input id="password" type="password" className="h-9" placeholder="optional" {...register("password")} />
            </div>
          </div>

          {connectMutation.isError && (
            <div className="text-xs bg-destructive/10 px-3 py-2.5 rounded-md space-y-1">
              <p className="text-destructive font-medium">
                {isServiceDown(connectMutation.error.message)
                  ? `Cannot reach ${dbLabels[selectedType] || selectedType} — check that the service is running and the host/port are correct.`
                  : connectMutation.error.message}
              </p>
            </div>
          )}

          <div className="flex gap-2">
            <Button
              type="submit"
              className="flex-1 h-9"
              disabled={connectMutation.isPending}
            >
              {connectMutation.isPending ? "Connecting..." : "Connect"}
            </Button>
            <Button
              type="button"
              variant="outline"
              className="h-9 px-3 text-xs"
              disabled={connectMutation.isPending}
              onClick={handleSubmit(handleSaveAndConnect)}
            >
              Save &amp; Connect
            </Button>
          </div>
        </form>
        </>)}

        {/* Save dialog */}
        {saveDialogOpen && (
          <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50">
            <div className="bg-card border border-border rounded-lg p-5 w-full max-w-sm shadow-lg space-y-4">
              <div>
                <h3 className="text-sm font-semibold">Save Connection</h3>
                <p className="text-xs text-muted-foreground mt-1">
                  Password will be encrypted with AES-256 at rest.
                </p>
              </div>
              <div className="space-y-1.5">
                <Label className="text-xs font-medium">Connection Name</Label>
                <Input
                  className="h-9"
                  value={saveName}
                  onChange={(e) => setSaveName(e.target.value)}
                  onKeyDown={(e) => e.key === "Enter" && confirmSave()}
                  autoFocus
                />
              </div>
              {saveConnectionMutation.isError && (
                <p className="text-xs text-destructive">{saveConnectionMutation.error.message}</p>
              )}
              <div className="flex gap-2 justify-end">
                <Button
                  variant="outline"
                  className="h-8 text-xs"
                  onClick={() => { setSaveDialogOpen(false); setPendingSave(null); }}
                >
                  Cancel
                </Button>
                <Button
                  className="h-8 text-xs"
                  onClick={confirmSave}
                  disabled={saveConnectionMutation.isPending || !saveName.trim()}
                >
                  {saveConnectionMutation.isPending ? "Saving..." : "Save & Connect"}
                </Button>
              </div>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
