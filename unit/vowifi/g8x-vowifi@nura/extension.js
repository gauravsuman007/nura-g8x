import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
import GObject from 'gi://GObject';

import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';
import {SystemIndicator} from 'resource:///org/gnome/shell/ui/quickSettings.js';

// The bridge creates this file while it is registered with the carrier.
const READY = GLib.build_filenamev([GLib.get_user_runtime_dir(), 'nura-vowifi', 'ready']);

const Indicator = GObject.registerClass(
class Indicator extends SystemIndicator {
    _init(icon) {
        super._init();
        this._icon = this._addIndicator();
        this._icon.gicon = icon;
        this._icon.visible = false;
    }

    refresh() {
        this._icon.visible = GLib.file_test(READY, GLib.FileTest.EXISTS);
    }
});

export default class WifiCallingExtension extends Extension {
    enable() {
        const icon = Gio.icon_new_for_string(`${this.path}/wifi-calling-symbolic.svg`);
        this._indicator = new Indicator(icon);
        Main.panel.statusArea.quickSettings.addExternalIndicator(this._indicator);
        this._indicator.refresh();
        this._timer = GLib.timeout_add_seconds(GLib.PRIORITY_LOW, 3, () => {
            this._indicator.refresh();
            return GLib.SOURCE_CONTINUE;
        });
    }

    disable() {
        GLib.source_remove(this._timer);
        this._indicator.destroy();
        this._indicator = null;
    }
}
