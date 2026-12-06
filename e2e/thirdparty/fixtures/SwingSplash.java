import javax.swing.*;
public final class SwingSplash {
    public static void main(String[] args) {
        SwingUtilities.invokeLater(() -> {
            JFrame frame = new JFrame("Startup splash");
            frame.add(new JLabel("Starting Swing controls")); frame.setSize(1024, 768); frame.setVisible(true);
            Timer timer = new Timer(1500, event -> {frame.dispose(); System.exit(0);}); timer.setRepeats(false); timer.start();
        });
    }
}
