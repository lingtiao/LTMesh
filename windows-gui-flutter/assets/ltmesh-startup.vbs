Set fso = CreateObject("Scripting.FileSystemObject")
Set shell = CreateObject("WScript.Shell")
base = fso.GetParentFolderName(WScript.ScriptFullName)
exe = fso.BuildPath(base, "ltmesh_gui.exe")
shell.Run """" & exe & """", 1, False
