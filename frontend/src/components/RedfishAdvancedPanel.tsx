import React, { useState } from 'react';
import { HardDrive, Zap, UploadCloud, Disc } from 'lucide-react';
import { api } from '../api';

interface RedfishAdvancedPanelProps {
  integrationId: string;
  integrationName: string;
  isAdmin: boolean;
  onMessage: (msg: string) => void;
}

export const RedfishAdvancedPanel: React.FC<RedfishAdvancedPanelProps> = ({
  integrationId,
  integrationName,
  isAdmin,
  onMessage,
}) => {
  const [openSection, setOpenSection] = useState<'none' | 'boot' | 'firmware' | 'power'>('none');
  const [bootTarget, setBootTarget] = useState<'Pxe' | 'Cd' | 'Usb' | 'Hdd' | 'BiosSetup' | 'None'>('Pxe');
  const [bootMode, setBootMode] = useState<'Once' | 'Continuous' | 'Disabled'>('Once');
  const [firmware, setFirmware] = useState<Array<{ id: string; name: string; version: string; updateable: boolean; health: string }>>([]);
  const [fwURI, setFwURI] = useState('');
  const [powerHist, setPowerHist] = useState<Awaited<ReturnType<typeof api.redfishPowerHistory>> | null>(null);
  const [busy, setBusy] = useState(false);

  const loadFirmware = async () => {
    setBusy(true);
    try {
      const res = await api.redfishFirmwareInventory(integrationId);
      setFirmware(res.firmware || []);
    } catch (err) {
      onMessage(err instanceof Error ? err.message : 'Failed to load firmware inventory');
    } finally {
      setBusy(false);
    }
  };

  const loadPower = async () => {
    setBusy(true);
    try {
      const res = await api.redfishPowerHistory(integrationId);
      setPowerHist(res);
    } catch (err) {
      onMessage(err instanceof Error ? err.message : 'Failed to load power history');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="pt-2 border-t border-slate-100 space-y-2.5 text-xs">
      <div className="flex flex-wrap gap-1.5">
        {isAdmin && (
          <button
            type="button"
            onClick={() => setOpenSection((s) => (s === 'boot' ? 'none' : 'boot'))}
            className={`inline-flex items-center gap-1 px-2 py-1 rounded border font-semibold cursor-pointer ${
              openSection === 'boot' ? 'bg-slate-800 text-white border-slate-800' : 'bg-white text-slate-700 border-slate-300 hover:bg-slate-50'
            }`}
          >
            <Disc className="w-3 h-3" /> Boot Order Override
          </button>
        )}
        <button
          type="button"
          onClick={() => {
            if (openSection === 'firmware') {
              setOpenSection('none');
            } else {
              setOpenSection('firmware');
              loadFirmware();
            }
          }}
          className={`inline-flex items-center gap-1 px-2 py-1 rounded border font-semibold cursor-pointer ${
            openSection === 'firmware' ? 'bg-slate-800 text-white border-slate-800' : 'bg-white text-slate-700 border-slate-300 hover:bg-slate-50'
          }`}
        >
          <HardDrive className="w-3 h-3" /> Firmware Inventory
        </button>
        <button
          type="button"
          onClick={() => {
            if (openSection === 'power') {
              setOpenSection('none');
            } else {
              setOpenSection('power');
              loadPower();
            }
          }}
          className={`inline-flex items-center gap-1 px-2 py-1 rounded border font-semibold cursor-pointer ${
            openSection === 'power' ? 'bg-slate-800 text-white border-slate-800' : 'bg-white text-slate-700 border-slate-300 hover:bg-slate-50'
          }`}
        >
          <Zap className="w-3 h-3" /> Power &amp; CO₂ History
        </button>
      </div>

      {openSection === 'boot' && isAdmin && (
        <div className="bg-slate-50 border border-slate-200 rounded p-3 flex flex-wrap items-end gap-2">
          <div>
            <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Next Boot Device</label>
            <select
              value={bootTarget}
              onChange={(e) => setBootTarget(e.target.value as typeof bootTarget)}
              className="px-2 py-1 border border-slate-300 rounded bg-white"
            >
              <option value="Pxe">PXE Network Boot</option>
              <option value="Cd">CD / Virtual ISO</option>
              <option value="Usb">USB</option>
              <option value="Hdd">Local Disk (HDD/NVMe)</option>
              <option value="BiosSetup">BIOS / UEFI Setup</option>
              <option value="None">Clear Override</option>
            </select>
          </div>
          <div>
            <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Override Mode</label>
            <select
              value={bootMode}
              onChange={(e) => setBootMode(e.target.value as typeof bootMode)}
              className="px-2 py-1 border border-slate-300 rounded bg-white"
            >
              <option value="Once">Once (Next Boot)</option>
              <option value="Continuous">Continuous</option>
              <option value="Disabled">Disabled</option>
            </select>
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={async () => {
              setBusy(true);
              try {
                await api.redfishBootOverride(integrationId, bootTarget, bootMode);
                onMessage(`Boot override set on ${integrationName}: ${bootTarget} (${bootMode}).`);
              } catch (err) {
                onMessage(err instanceof Error ? err.message : 'Boot override failed');
              } finally {
                setBusy(false);
              }
            }}
            className="px-3 py-1 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
          >
            Apply Boot Override
          </button>
        </div>
      )}

      {openSection === 'firmware' && (
        <div className="bg-slate-50 border border-slate-200 rounded p-3 space-y-2.5">
          {firmware.length === 0 ? (
            <div className="text-slate-500">{busy ? 'Querying Redfish UpdateService...' : 'No firmware entries returned.'}</div>
          ) : (
            <div className="max-h-40 overflow-auto border border-slate-200 rounded bg-white divide-y divide-slate-100">
              {firmware.map((fw) => (
                <div key={fw.id} className="px-2.5 py-1.5 flex items-center justify-between gap-2">
                  <span className="font-semibold text-slate-800">{fw.name || fw.id}</span>
                  <span className="font-mono text-slate-600">{fw.version}</span>
                </div>
              ))}
            </div>
          )}
          {isAdmin && (
            <div className="flex gap-2">
              <input
                value={fwURI}
                onChange={(e) => setFwURI(e.target.value)}
                placeholder="https://firmware.internal/bios-update.bin (Redfish SimpleUpdate URI)"
                className="flex-1 px-2 py-1 border border-slate-300 rounded bg-white font-mono text-[11px]"
              />
              <button
                type="button"
                disabled={!fwURI.trim() || busy}
                onClick={async () => {
                  if (!window.confirm(`Submit Redfish SimpleUpdate to "${integrationName}" from ${fwURI}?`)) return;
                  setBusy(true);
                  try {
                    await api.redfishFirmwareUpdate(integrationId, fwURI.trim());
                    setFwURI('');
                    onMessage(`Firmware update submitted to ${integrationName}.`);
                  } catch (err) {
                    onMessage(err instanceof Error ? err.message : 'Firmware update failed');
                  } finally {
                    setBusy(false);
                  }
                }}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-900 disabled:opacity-40 text-white font-semibold cursor-pointer"
              >
                <UploadCloud className="w-3 h-3" /> Push Update
              </button>
            </div>
          )}
        </div>
      )}

      {openSection === 'power' && (
        <div className="bg-slate-50 border border-slate-200 rounded p-3 space-y-2.5">
          <div className="flex items-center justify-between">
            <div className="font-semibold text-slate-800">Power Consumption &amp; Carbon Estimate</div>
            <button
              type="button"
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  const s = await api.redfishSamplePower(integrationId);
                  onMessage(`Recorded ${s.watts} W sample for ${integrationName}.`);
                  await loadPower();
                } catch (err) {
                  onMessage(err instanceof Error ? err.message : 'Power sample failed');
                } finally {
                  setBusy(false);
                }
              }}
              className="px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
            >
              Sample Watts Now
            </button>
          </div>
          {powerHist && (
            <>
              <div className="grid grid-cols-4 gap-2 text-center">
                <div className="bg-white border border-slate-200 rounded p-2">
                  <div className="text-[10px] text-slate-500">Avg Power</div>
                  <div className="font-bold text-slate-900">{powerHist.avg_watts} W</div>
                </div>
                <div className="bg-white border border-slate-200 rounded p-2">
                  <div className="text-[10px] text-slate-500">Est. Monthly</div>
                  <div className="font-bold text-slate-900">{powerHist.monthly_kwh} kWh</div>
                </div>
                <div className="bg-white border border-slate-200 rounded p-2">
                  <div className="text-[10px] text-slate-500">Est. Cost</div>
                  <div className="font-bold text-slate-900">€{powerHist.monthly_cost_eur.toFixed(2)}</div>
                </div>
                <div className="bg-white border border-slate-200 rounded p-2">
                  <div className="text-[10px] text-slate-500">Est. CO₂</div>
                  <div className="font-bold text-emerald-800">{powerHist.monthly_co2_kg} kg</div>
                </div>
              </div>
              {powerHist.samples.length > 1 && (
                <svg viewBox="0 0 320 64" className="w-full h-16 bg-white border border-slate-200 rounded">
                  {(() => {
                    const maxW = Math.max(...powerHist.samples.map((s) => s.watts), 1);
                    const pts = powerHist.samples
                      .map((s, idx) => {
                        const x = (idx / Math.max(powerHist.samples.length - 1, 1)) * 310 + 5;
                        const y = 58 - (s.watts / maxW) * 50;
                        return `${x},${y}`;
                      })
                      .join(' ');
                    return <polyline fill="none" stroke="#0d9488" strokeWidth="2" points={pts} />;
                  })()}
                </svg>
              )}
              {powerHist.samples.length === 0 && (
                <div className="text-slate-400 text-center py-2">No power samples logged yet. Click &ldquo;Sample Watts Now&rdquo;.</div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
};
