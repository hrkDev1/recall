import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import Quickshell.Wayland

ShellRoot {
    id: root

    property string query: ""
    property var backendResults: []
    property int selectedIndex: 0
    property bool searching: false

    ListModel {
        id: resultsModel
    }

    function sendSocketPayload(obj) {
        if (!ctxSocket.connected) {
            ctxSocket.connected = true;
        }
        ctxSocket.write(JSON.stringify(obj) + "\n");
        ctxSocket.flush();
    }

    function sendQuery(mode) {
        if (mode === "deep" && root.query.trim() === "") {
            return;
        }
        if (mode === "deep") {
            root.searching = true;
        }
        sendSocketPayload({
            q: root.query,
            mode: mode
        });
    }

    function rebuildList() {
        resultsModel.clear();
        for (let i = 0; i < root.backendResults.length; i++) {
            const item = root.backendResults[i];
            resultsModel.append({
                itemType: item.type || "app",
                title: item.title || "",
                sub: item.sub || "",
                path: item.path || "",
                exec: item.exec || "",
                workDir: item.work_dir || "",
                terminal: !!item.terminal,
                iconName: item.icon || "",
                iconUrl: item.icon ? Quickshell.iconPath(item.icon, true) : "",
                desktopId: item.desktop_id || "",
                categories: item.categories || "",
                binary: item.binary || ""
            });
        }
        if (root.selectedIndex >= resultsModel.count) {
            root.selectedIndex = Math.max(0, resultsModel.count - 1);
        }
    }

    function activateSelected() {
        if (root.selectedIndex < 0 || root.selectedIndex >= root.backendResults.length) {
            return;
        }
        const item = root.backendResults[root.selectedIndex];
        sendSocketPayload({
            action: "launch",
            item: item
        });
        Qt.quit();
    }

    Socket {
        id: ctxSocket
        path: (Quickshell.env("XDG_RUNTIME_DIR") || "/tmp") + "/ctx.sock"
        connected: true

        parser: SplitParser {
            onRead: function(line) {
                if (!line || line.trim() === "") {
                    return;
                }
                try {
                    const resp = JSON.parse(line);
                    if (resp.results !== undefined) {
                        root.searching = false;
                        root.backendResults = resp.results || [];
                        root.selectedIndex = 0;
                        root.rebuildList();
                    }
                } catch (e) {
                }
            }
        }
    }

    Timer {
        id: deepDebounce
        interval: 200
        repeat: false
        onTriggered: root.sendQuery("deep")
    }

    PanelWindow {
        id: launcherWindow
        visible: true
        anchors {
            top: true
            left: true
            right: true
            bottom: true
        }
        color: "transparent"
        WlrLayershell.layer: WlrLayer.Overlay
        WlrLayershell.keyboardFocus: WlrKeyboardFocus.Exclusive

        MouseArea {
            anchors.fill: parent
            onClicked: Qt.quit()
        }

        Rectangle {
            id: card
            width: 680
            height: Math.min(540, 120 + resultsModel.count * 56)
            anchors.centerIn: parent
            radius: 14
            color: "#1e1e2e"
            border.color: "#45475a"
            border.width: 1

            MouseArea {
                anchors.fill: parent
                onClicked: function(mouse) { mouse.accepted = true; }
            }

            ColumnLayout {
                anchors.fill: parent
                anchors.margins: 16
                spacing: 12

                Rectangle {
                    Layout.fillWidth: true
                    height: 46
                    radius: 10
                    color: "#181825"
                    border.color: "#89b4fa"
                    border.width: 1

                    RowLayout {
                        anchors.fill: parent
                        anchors.leftMargin: 14
                        anchors.rightMargin: 14
                        spacing: 10

                        Text {
                            text: ">"
                            color: "#89b4fa"
                            font.pixelSize: 16
                            font.bold: true
                        }

                        TextInput {
                            id: searchInput
                            Layout.fillWidth: true
                            focus: true
                            color: "#cdd6f4"
                            font.pixelSize: 15
                            clip: true
                            verticalAlignment: TextInput.AlignVCenter

                            onTextChanged: {
                                root.query = text;
                                root.selectedIndex = 0;
                                root.sendQuery("fast");
                                if (text.trim() !== "") {
                                    deepDebounce.restart();
                                } else {
                                    deepDebounce.stop();
                                    root.searching = false;
                                }
                            }

                            Keys.onPressed: function(event) {
                                if (event.key === Qt.Key_Escape) {
                                    Qt.quit();
                                    event.accepted = true;
                                } else if (event.key === Qt.Key_Return || event.key === Qt.Key_Enter) {
                                    root.activateSelected();
                                    event.accepted = true;
                                } else if (event.key === Qt.Key_Down || (event.key === Qt.Key_N && (event.modifiers & Qt.ControlModifier))) {
                                    if (resultsModel.count > 0) {
                                        root.selectedIndex = (root.selectedIndex + 1) % resultsModel.count;
                                    }
                                    event.accepted = true;
                                } else if (event.key === Qt.Key_Up || (event.key === Qt.Key_P && (event.modifiers & Qt.ControlModifier))) {
                                    if (resultsModel.count > 0) {
                                        root.selectedIndex = (root.selectedIndex - 1 + resultsModel.count) % resultsModel.count;
                                    }
                                    event.accepted = true;
                                }
                            }
                        }

                        Text {
                            text: root.searching ? "searching..." : (resultsModel.count + " items")
                            color: "#7f849c"
                            font.pixelSize: 12
                        }
                    }
                }

                ListView {
                    id: resultsView
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    clip: true
                    spacing: 4
                    model: resultsModel
                    currentIndex: root.selectedIndex

                    delegate: Rectangle {
                        width: resultsView.width
                        height: 52
                        radius: 8
                        color: index === root.selectedIndex ? "#26263a" : "transparent"

                        RowLayout {
                            anchors.fill: parent
                            anchors.leftMargin: 10
                            anchors.rightMargin: 10
                            spacing: 12

                            Image {
                                width: 28
                                height: 28
                                source: model.iconUrl
                                visible: model.iconUrl !== ""
                                fillMode: Image.PreserveAspectFit
                            }

                            Rectangle {
                                width: 28
                                height: 28
                                radius: 6
                                color: "#313244"
                                visible: model.iconUrl === ""

                                Text {
                                    anchors.centerIn: parent
                                    text: model.itemType === "tool" ? ">_" : (model.itemType === "file" ? "F" : (model.itemType === "note" ? "D" : model.title.slice(0, 1).toUpperCase()))
                                    color: "#89b4fa"
                                    font.bold: true
                                    font.pixelSize: 12
                                }
                            }

                            ColumnLayout {
                                Layout.fillWidth: true
                                spacing: 2

                                Text {
                                    Layout.fillWidth: true
                                    text: model.title
                                    color: index === root.selectedIndex ? "#89b4fa" : "#cdd6f4"
                                    font.bold: true
                                    font.pixelSize: 14
                                    elide: Text.ElideRight
                                }

                                Text {
                                    Layout.fillWidth: true
                                    text: model.sub
                                    color: "#7f849c"
                                    font.pixelSize: 11
                                    elide: Text.ElideRight
                                }
                            }

                            Rectangle {
                                width: badgeText.implicitWidth + 14
                                height: 22
                                radius: 5
                                color: "#181825"
                                border.color: "#45475a"

                                Text {
                                    id: badgeText
                                    anchors.centerIn: parent
                                    text: model.itemType.toUpperCase()
                                    color: "#89b4fa"
                                    font.pixelSize: 10
                                    font.bold: true
                                }
                            }
                        }

                        MouseArea {
                            anchors.fill: parent
                            hoverEnabled: true
                            onEntered: root.selectedIndex = index
                            onClicked: {
                                root.selectedIndex = index;
                                root.activateSelected();
                            }
                        }
                    }
                }
            }
        }
    }

    Component.onCompleted: {
        searchInput.forceActiveFocus();
        root.sendQuery("fast");
    }
}
